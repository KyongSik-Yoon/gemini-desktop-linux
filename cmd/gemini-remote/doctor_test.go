package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDiagnoseErrorHint(t *testing.T) {
	cases := []struct {
		name      string
		checkName string
		err       error
		wantSub   string
	}{
		{
			name:      "OAuth 만료",
			checkName: "oauth_token",
			err:       errors.New("rpc error: code = Unauthenticated"),
			wantSub:   "gemini-remote login",
		},
		{
			name:      "메타데이터/버전 불일치",
			checkName: "robin_user_status",
			err:       errors.New("INVALID_ARGUMENT: ClientType is UNSPECIFIED"),
			wantSub:   "UPSTREAM_SYNC.md",
		},
		{
			name:      "RPC 미구현",
			checkName: "robin_conversations",
			err:       errors.New("gRPC status=12 UNIMPLEMENTED"),
			wantSub:   "Diff",
		},
		{
			name:      "ToS 동의 필요",
			checkName: "robin_user_status",
			err:       errors.New("gRPC 오류 (status=9, code=1040, msg=Review the updated Terms of Service)"),
			wantSub:   "gemini-remote accept-tos",
		},
		{
			name:      "Punctual 기본 힌트",
			checkName: "punctual_choose_server",
			err:       errors.New("unexpected wire EOF"),
			wantSub:   "GEMINI_DEBUG_WIRE=1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := diagnoseErrorHint(tc.checkName, tc.err)
			if !strings.Contains(got, tc.wantSub) {
				t.Fatalf("힌트에 %q가 포함되어야 함: got=%q", tc.wantSub, got)
			}
		})
	}
}

func TestRunDoctorCheckPropagatesParentContext(t *testing.T) {
	parentCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	chk := runDoctorCheck(parentCtx, "cancel_test", func(c context.Context) (doctorStatus, string, string) {
		<-c.Done()
		return doctorFail, c.Err().Error(), ""
	})
	elapsed := time.Since(start)
	if elapsed > 1*time.Second {
		t.Fatalf("부모 컨텍스트 취소가 runDoctorCheck에 즉시 전파되어야 합니다: elapsed=%v", elapsed)
	}
	if chk.Status != doctorFail || !strings.Contains(chk.Detail, "context canceled") {
		t.Fatalf("취소 결과 불일치: %+v", chk)
	}
}
