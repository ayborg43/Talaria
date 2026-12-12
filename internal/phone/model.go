package phone

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"talaria/internal/provider"
)

// ModelQuiet is how long the phone's model may go without writing anything before the request is given up. Loading
// a model from storage and reading a long prompt on a phone's processor can take a while before the first word.
var ModelQuiet = 3 * time.Minute

// Model asks the phone's own model for a reply (a profile of type "phone"). Each piece it writes goes to onText.
func (h *Hub) Model(ctx context.Context, msgs []provider.PhoneMsg, maxTokens int, onText func(string)) (provider.PhoneReply, error) {
	args, _ := json.Marshal(map[string]any{"messages": msgs, "max_tokens": maxTokens})
	raw, err := h.CallStream(ctx, OpModel, args, ModelQuiet, onText)
	if err != nil {
		return provider.PhoneReply{}, fmt.Errorf("the phone's model: %w", err)
	}
	var r provider.PhoneReply
	if err := json.Unmarshal(raw, &r); err != nil {
		return provider.PhoneReply{}, fmt.Errorf("the phone's model sent an answer that could not be read: %w", err)
	}
	return r, nil
}
