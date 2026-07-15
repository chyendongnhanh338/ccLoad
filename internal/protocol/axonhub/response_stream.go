package axonhub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"ccLoad/internal/protocol"

	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/transformer"
)

// eventPipe is a long-lived Stream[*httpclient.StreamEvent] fed one SSE event at a time.
type eventPipe struct {
	ch     chan *httpclient.StreamEvent
	cur    *httpclient.StreamEvent
	err    error
	closed bool
	mu     sync.Mutex
}

func newEventPipe() *eventPipe {
	return &eventPipe{ch: make(chan *httpclient.StreamEvent, 256)}
}

func (p *eventPipe) Next() bool {
	ev, ok := <-p.ch
	if !ok {
		return false
	}
	p.cur = ev
	return true
}

func (p *eventPipe) Current() *httpclient.StreamEvent { return p.cur }

func (p *eventPipe) Err() error { return p.err }

func (p *eventPipe) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		close(p.ch)
	}
	return nil
}

func (p *eventPipe) Push(ev *httpclient.StreamEvent) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return fmt.Errorf("event pipe closed")
	}
	p.mu.Unlock()
	p.ch <- ev
	return nil
}

type streamSession struct {
	from     protocol.Protocol
	to       protocol.Protocol
	pipe     *eventPipe
	outCh    chan []byte
	errCh    chan error
	cancel   context.CancelFunc
	once     sync.Once
	finished bool
	done     chan struct{}
}

func startStreamSession(ctx context.Context, from, to protocol.Protocol) (*streamSession, error) {
	outbound, err := NewOutbound(from)
	if err != nil {
		return nil, err
	}
	inbound, err := NewInbound(to)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithCancel(ctx)
	pipe := newEventPipe()
	sess := &streamSession{
		from:   from,
		to:     to,
		pipe:   pipe,
		outCh:  make(chan []byte, 256),
		errCh:  make(chan error, 1),
		cancel: cancel,
		done:   make(chan struct{}),
	}

	go sess.run(runCtx, outbound, inbound)
	return sess, nil
}

func (s *streamSession) run(ctx context.Context, outbound transformer.Outbound, inbound transformer.Inbound) {
	defer close(s.outCh)
	defer close(s.done)

	dummyReq := &httpclient.Request{
		Method:      http.MethodPost,
		ContentType: "application/json",
		Headers:     http.Header{"Content-Type": []string{"application/json"}},
	}

	llmStream, err := outbound.TransformStream(ctx, dummyReq, s.pipe)
	if err != nil {
		select {
		case s.errCh <- fmt.Errorf("outbound stream %s: %w", s.from, err):
		default:
		}
		return
	}
	defer llmStream.Close()

	clientStream, err := inbound.TransformStream(ctx, llmStream)
	if err != nil {
		select {
		case s.errCh <- fmt.Errorf("inbound stream %s: %w", s.to, err):
		default:
		}
		return
	}
	defer clientStream.Close()

	for clientStream.Next() {
		ev := clientStream.Current()
		if ev == nil {
			continue
		}
		var frame []byte
		if string(ev.Data) == "[DONE]" {
			frame = formatDONE()
		} else {
			frame = formatStreamEventSSE(ev.Type, ev.Data)
		}
		select {
		case s.outCh <- frame:
		case <-ctx.Done():
			return
		}
	}
	if err := clientStream.Err(); err != nil {
		select {
		case s.errCh <- err:
		default:
		}
	}
}

func (s *streamSession) drainAvailable() [][]byte {
	var chunks [][]byte
	for {
		select {
		case frame, ok := <-s.outCh:
			if !ok {
				return chunks
			}
			if len(frame) > 0 {
				chunks = append(chunks, frame)
			}
		default:
			return chunks
		}
	}
}

func (s *streamSession) pushAndDrain(ev *httpclient.StreamEvent, terminal bool) ([][]byte, error) {
	if s.finished && !terminal {
		return nil, nil
	}
	if !s.finished {
		if err := s.pipe.Push(ev); err != nil {
			return nil, err
		}
	}
	if terminal && !s.finished {
		_ = s.pipe.Close()
		s.finished = true
	}

	time.Sleep(2 * time.Millisecond)
	chunks := s.drainAvailable()

	if !terminal {
		deadline := time.Now().Add(30 * time.Millisecond)
		for time.Now().Before(deadline) {
			select {
			case err := <-s.errCh:
				if err != nil {
					return chunks, err
				}
			case frame, ok := <-s.outCh:
				if !ok {
					return chunks, nil
				}
				if len(frame) > 0 {
					chunks = append(chunks, frame)
				}
				chunks = append(chunks, s.drainAvailable()...)
			default:
				time.Sleep(1 * time.Millisecond)
			}
		}
		return chunks, nil
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		select {
		case err := <-s.errCh:
			if err != nil {
				return chunks, err
			}
		case frame, ok := <-s.outCh:
			if !ok {
				return chunks, nil
			}
			if len(frame) > 0 {
				chunks = append(chunks, frame)
			}
		case <-s.done:
			chunks = append(chunks, s.drainAvailable()...)
			return chunks, nil
		case <-time.After(time.Until(deadline)):
			chunks = append(chunks, s.drainAvailable()...)
			return chunks, nil
		}
	}
}

func (s *streamSession) close() {
	s.once.Do(func() {
		_ = s.pipe.Close()
		if s.cancel != nil {
			s.cancel()
		}
	})
}

func isTerminalUpstreamEvent(from protocol.Protocol, ev *httpclient.StreamEvent) bool {
	if ev == nil {
		return false
	}
	data := strings.TrimSpace(string(ev.Data))
	if data == "[DONE]" {
		return true
	}
	typ := ev.Type
	if typ == "" && strings.HasPrefix(data, "{") {
		if i := strings.Index(data, `"type"`); i >= 0 {
			rest := data[i+6:]
			if j := strings.Index(rest, `"`); j >= 0 {
				rest = rest[j+1:]
				if k := strings.Index(rest, `"`); k >= 0 {
					typ = rest[:k]
				}
			}
		}
	}
	switch from {
	case protocol.Anthropic:
		return typ == "message_stop"
	case protocol.OpenAI:
		return data == "[DONE]"
	case protocol.Codex:
		return typ == "response.completed" || typ == "response.failed" ||
			strings.Contains(data, `"type":"response.completed"`) ||
			strings.Contains(data, `"type":"response.failed"`)
	case protocol.Gemini:
		return false
	default:
		return false
	}
}

func translateResponseStream(
	ctx context.Context,
	from, to protocol.Protocol,
	modelName string,
	originalRequestRawJSON, requestRawJSON, rawJSON []byte,
	param *any,
) ([][]byte, error) {
	if from == to {
		return [][]byte{rawJSON}, nil
	}
	_ = modelName
	_ = originalRequestRawJSON
	_ = requestRawJSON

	if param == nil {
		return nil, fmt.Errorf("stream state param is required")
	}

	var sess *streamSession
	if *param == nil {
		s, err := startStreamSession(ctx, from, to)
		if err != nil {
			return nil, err
		}
		*param = s
		sess = s
	} else {
		var ok bool
		sess, ok = (*param).(*streamSession)
		if !ok || sess == nil {
			return nil, fmt.Errorf("invalid stream session state")
		}
	}

	ev, err := parseSSEToStreamEvent(rawJSON)
	if err != nil {
		return nil, err
	}
	if ev.Type == "" && from == protocol.Anthropic {
		data := string(ev.Data)
		switch {
		case strings.Contains(data, `"type":"message_start"`):
			ev.Type = "message_start"
		case strings.Contains(data, `"type":"content_block_start"`):
			ev.Type = "content_block_start"
		case strings.Contains(data, `"type":"content_block_delta"`):
			ev.Type = "content_block_delta"
		case strings.Contains(data, `"type":"content_block_stop"`):
			ev.Type = "content_block_stop"
		case strings.Contains(data, `"type":"message_delta"`):
			ev.Type = "message_delta"
		case strings.Contains(data, `"type":"message_stop"`):
			ev.Type = "message_stop"
		case strings.Contains(data, `"type":"ping"`):
			ev.Type = "ping"
		case strings.Contains(data, `"type":"error"`):
			ev.Type = "error"
		}
	}

	terminal := isTerminalUpstreamEvent(from, ev)
	chunks, err := sess.pushAndDrain(ev, terminal)
	if err != nil {
		sess.close()
		return chunks, err
	}
	if terminal {
		sess.close()
	}
	return chunks, nil
}
