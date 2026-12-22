package robin

import (
	"errors"
	"testing"
)

func TestIsPermanentError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", want: false},
		{name: "not found", err: newGRPCStatusError("rpc", "5", "not found"), want: true},
		{name: "permission denied", err: newGRPCStatusError("rpc", "7", "permission denied"), want: true},
		{name: "invalid argument", err: newGRPCStatusError("rpc", "3", "invalid argument"), want: true},
		{name: "failed precondition", err: newGRPCStatusError("rpc", "9", "failed precondition"), want: true},
		{name: "unimplemented", err: newGRPCStatusError("rpc", "12", "unimplemented"), want: true},
		{name: "unauthenticated", err: newGRPCStatusError("rpc", "16", "unauthenticated"), want: true},
		{name: "deadline exceeded", err: newGRPCStatusError("rpc", "4", "deadline exceeded"), want: false},
		{name: "unavailable", err: newGRPCStatusError("rpc", "14", "unavailable"), want: false},
		{name: "internal", err: newGRPCStatusError("rpc", "13", "internal"), want: false},
		{name: "formatted permanent", err: errors.New("gRPC 오류 (status=5, msg=conversation not found)"), want: true},
		{name: "formatted failed precondition", err: errors.New("gRPC 오류 (status=9, msg=failed precondition)"), want: true},
		{name: "formatted unimplemented", err: errors.New("gRPC 오류 (status=12, msg=unimplemented)"), want: true},
		{name: "transient", err: errors.New("connection reset by peer"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsPermanentError(tt.err); got != tt.want {
				t.Fatalf("IsPermanentError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
