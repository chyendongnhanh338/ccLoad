// Package axonhub implements protocol.Registry transforms using
// github.com/looplj/axonhub/llm Inbound/Outbound transformers.
package axonhub

import (
	// Keep the published llm module as a direct dependency for the protocol engine.
	_ "github.com/looplj/axonhub/llm"
)
