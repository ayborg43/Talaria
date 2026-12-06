package tool

import (
	"context"
	"errors"
	"testing"
)

func TestUncertainKeepsTheCauseAndTheMessage(t *testing.T) {
	cause := errors.New("the connection was lost")
	err := Uncertain(cause)
	if !IsUncertain(err) || !errors.Is(err, cause) || err.Error() != cause.Error() {
		t.Fatalf("%v", err)
	}
	if !errors.Is(Uncertain(context.DeadlineExceeded), context.DeadlineExceeded) {
		t.Fatal("a timeout stays a timeout to anything that asks")
	}
	if Uncertain(nil) != nil || IsUncertain(cause) || IsUncertain(nil) {
		t.Fatal("only a marked error is uncertain, and nil stays nil")
	}
	if again := Uncertain(err); again != err {
		t.Fatal("marking twice does not wrap twice")
	}
}
