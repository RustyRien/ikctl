package ik

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestExecute(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		code    int
		wantOut string
		wantErr string
	}{
		{"needs a terminal", nil, ExitUsage, "", "interactive terminal"},
		{"too many args", []string{"rs", "extra"}, ExitUsage, "", "Run 'ik --help'"},
		{"unknown flag", []string{"--nope"}, ExitUsage, "", "unknown flag"},
		{"version", []string{"--version"}, ExitOK, "ik ", ""},
		{"help", []string{"--help"}, ExitOK, "interactive terminal UI", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := Execute(context.Background(), IOStreams{In: strings.NewReader(""), Out: &out, ErrOut: &errOut}, tt.args)
			if code != tt.code || !strings.Contains(out.String(), tt.wantOut) || !strings.Contains(errOut.String(), tt.wantErr) {
				t.Errorf("exit %d (want %d)\nstdout: %s\nstderr: %s", code, tt.code, out.String(), errOut.String())
			}
		})
	}
}
