package mcp

import (
	"errors"
	"io"
	"testing"

	"talaria/internal/tool"
)

// A server that answered, one way or the other, did not take the call; one that went quiet may have.
func TestOnlyASilentServerLeavesAToolCallUncertain(t *testing.T) {
	for name, c := range map[string]struct {
		err       error
		uncertain bool
	}{
		"a protocol error":     {&rpcError{Code: -32602, Message: "bad arguments"}, false},
		"a refusal (HTTP 403)": {&httpStatusError{Status: 403}, false},
		"the session expired":  {errSessionExpired, false},
		"the server fell over": {&httpStatusError{Status: 502}, true},
		"the connection broke": {io.ErrUnexpectedEOF, true},
		"nothing came back":    {errors.New("read tcp: i/o timeout"), true},
	} {
		if got := tool.IsUncertain(unsure(c.err)); got != c.uncertain {
			t.Errorf("%s: uncertain = %v, want %v", name, got, c.uncertain)
		}
	}
}
