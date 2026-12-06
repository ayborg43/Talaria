package mcp

import (
	"errors"

	"talaria/internal/tool"
)

// unsure marks a failed tool call as one that may nevertheless have run on the server, unless the server
// answered: a protocol error, or an HTTP reply below 500, says it did not take the call.
func unsure(err error) error {
	var rpc *rpcError
	var status *httpStatusError
	switch {
	case errors.As(err, &rpc), errors.As(err, &status) && status.Status < 500, errors.Is(err, errSessionExpired):
		return err
	}
	return tool.Uncertain(err)
}
