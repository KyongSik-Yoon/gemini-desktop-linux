package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/proto"
)

type fakeAcceptTosClient struct {
	status      *proto.UserStatusResult
	statusErr   error
	acceptErr   error
	statusCalls int
	acceptCalls int
}

func (f *fakeAcceptTosClient) GetUserStatus(ctx context.Context) (*proto.UserStatusResult, error) {
	f.statusCalls++
	return f.status, f.statusErr
}

func (f *fakeAcceptTosClient) AcceptTermsOfService(ctx context.Context) error {
	f.acceptCalls++
	return f.acceptErr
}

type failOnRead struct{}

func (failOnRead) Read([]byte) (int, error) {
	return 0, errors.New("stdin should not be read")
}

func TestRunAcceptTosHelp(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		t.Run(flag, func(t *testing.T) {
			client := &fakeAcceptTosClient{}
			var out bytes.Buffer
			err := runAcceptTos(context.Background(), []string{flag}, failOnRead{}, &out, client)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if client.statusCalls != 0 || client.acceptCalls != 0 {
				t.Fatalf("expected 0 RPC calls, got status=%d accept=%d", client.statusCalls, client.acceptCalls)
			}
			got := out.String()
			for _, want := range []string{
				"accept-tos",
				"--yes",
				"-y",
				"https://policies.google.com/terms/generative-ai",
				"https://policies.google.com/terms",
			} {
				if !strings.Contains(got, want) {
					t.Fatalf("help output missing %q: %s", want, got)
				}
			}
		})
	}
}

func TestRunAcceptTosUnknownArg(t *testing.T) {
	client := &fakeAcceptTosClient{}
	var out bytes.Buffer
	err := runAcceptTos(context.Background(), []string{"--unknown"}, failOnRead{}, &out, client)
	if err == nil {
		t.Fatal("expected error for unknown flag")
	}
	if client.statusCalls != 0 || client.acceptCalls != 0 {
		t.Fatalf("expected 0 RPC calls, got status=%d accept=%d", client.statusCalls, client.acceptCalls)
	}
}

func TestRunAcceptTosNotRequired(t *testing.T) {
	client := &fakeAcceptTosClient{
		status: &proto.UserStatusResult{UserStatus: proto.UserStatusEligible},
	}
	var out bytes.Buffer
	err := runAcceptTos(context.Background(), nil, failOnRead{}, &out, client)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if client.statusCalls != 1 || client.acceptCalls != 0 {
		t.Fatalf("unexpected calls: status=%d accept=%d", client.statusCalls, client.acceptCalls)
	}
	if !strings.Contains(out.String(), "Gemini 서비스 약관(ToS) 동의가 필요하지 않습니다.") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestRunAcceptTosPromptFlows(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		stdin      string
		failRead   bool
		wantAccept int
	}{
		{name: "decline n", stdin: "n\n", wantAccept: 0},
		{name: "eof", stdin: "", wantAccept: 0},
		{name: "confirm y", stdin: "y\n", wantAccept: 1},
		{name: "flag --yes", args: []string{"--yes"}, failRead: true, wantAccept: 1},
		{name: "flag -y", args: []string{"-y"}, failRead: true, wantAccept: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeAcceptTosClient{
				status: &proto.UserStatusResult{UserStatus: proto.UserStatusTosRequired},
			}
			var out bytes.Buffer
			var in = strings.NewReader(tc.stdin)
			err := func() error {
				if tc.failRead {
					return runAcceptTos(context.Background(), tc.args, failOnRead{}, &out, client)
				}
				return runAcceptTos(context.Background(), tc.args, in, &out, client)
			}()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(out.String(), "https://policies.google.com/terms/generative-ai") {
				t.Fatalf("output missing generative-ai terms URL: %s", out.String())
			}
			if client.acceptCalls != tc.wantAccept {
				t.Fatalf("accept calls mismatch: got=%d want=%d", client.acceptCalls, tc.wantAccept)
			}
		})
	}
}

func TestRunAcceptTosNonTosError(t *testing.T) {
	wantErr := errors.New("network failure")
	client := &fakeAcceptTosClient{
		statusErr: wantErr,
	}
	var out bytes.Buffer
	err := runAcceptTos(context.Background(), []string{"--yes"}, failOnRead{}, &out, client)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
	if client.acceptCalls != 0 {
		t.Fatalf("expected 0 accept calls, got %d", client.acceptCalls)
	}
}
