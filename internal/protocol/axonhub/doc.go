// Package axonhub implements protocol.Registry transforms using
// github.com/looplj/axonhub/llm Inbound/Outbound transformers.
//
// Conversion uses a star topology: client protocol → unified llm.Request →
// upstream protocol (and the reverse for responses). Same-protocol pairs
// passthrough without calling transformers.
package axonhub
