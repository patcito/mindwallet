package main

import (
	"bytes"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseArgs_InteractiveDefault(t *testing.T) {
	cfg, err := parseArgs([]string{"mindwallet", "ethereum"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.inline {
		t.Fatalf("expected interactive mode by default")
	}
	if cfg.currency != "ethereum" || cfg.hashPad != 4 {
		t.Fatalf("unexpected currency/hashPad: %+v", cfg)
	}
	if cfg.strong != "" {
		t.Fatalf("expected default strength, got %q", cfg.strong)
	}

	for _, strength := range []string{"normal", "strong", "super_strong", "ridiculously_strong"} {
		cfg, err := parseArgs([]string{"mindwallet", "bitcoin", strength})
		if err != nil {
			t.Fatalf("strength %q: unexpected error: %v", strength, err)
		}
		if cfg.inline {
			t.Fatalf("strength %q: expected interactive mode", strength)
		}
		if cfg.strong != strength || cfg.hashPad != 1 {
			t.Fatalf("strength %q: unexpected cfg %+v", strength, cfg)
		}
	}
}

func TestParseArgs_Inline(t *testing.T) {
	cfg, err := parseArgs([]string{"mindwallet", "monero", "MyPassword", "MyPassphrase"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.inline {
		t.Fatalf("expected inline mode")
	}
	if cfg.currency != "monero" || cfg.hashPad != 3 || cfg.passphrase != "MyPassword" || cfg.salt != "MyPassphrase" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}

	cfg, err = parseArgs([]string{"mindwallet", "litecoin", "pw", "salt", "strong"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.inline || cfg.hashPad != 2 || cfg.strong != "strong" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
}

func TestParseArgs_ErrorsAndHelp(t *testing.T) {
	cfg, err := parseArgs([]string{"mindwallet", "--help"})
	if err != nil || !cfg.showHelp {
		t.Fatalf("expected showHelp=true, got cfg=%+v err=%v", cfg, err)
	}

	cases := [][]string{
		{"mindwallet"},
		{"mindwallet", "dogecoin"},
		{"mindwallet", "bitcoin", "only_one_secret"},
		{"mindwallet", "bitcoin", "pw", "salt", "invalid_strength"},
		{"mindwallet", "bitcoin", "pw", "salt", "normal", "extra"},
	}
	for _, args := range cases {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("expected error for args %v, got nil", args)
		}
	}
}

func TestSecretPrompt_TTYNoEcho(t *testing.T) {
	var promptBuf bytes.Buffer
	responses := [][]byte{[]byte("secret-pw"), []byte("secret-salt")}
	idx := 0

	p := &secretPrompt{
		promptOut: &promptBuf,
		isTTY:     func() bool { return true },
		readNoEcho: func() ([]byte, error) {
			res := responses[idx]
			idx++
			return res, nil
		},
	}

	pw, salt, err := p.readSecrets()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pw != "secret-pw" || salt != "secret-salt" {
		t.Fatalf("got (%q, %q), want (%q, %q)", pw, salt, "secret-pw", "secret-salt")
	}
	out := promptBuf.String()
	if !strings.Contains(out, "Password: ") || !strings.Contains(out, "Passphrase (salt): ") {
		t.Fatalf("missing prompts in %q", out)
	}
	if strings.Contains(out, "secret-pw") || strings.Contains(out, "secret-salt") {
		t.Fatalf("secrets must not be echoed to prompt output: %q", out)
	}
}

func TestSecretPrompt_TTYError(t *testing.T) {
	wantErr := errors.New("interrupted")
	p := &secretPrompt{
		promptOut:  io.Discard,
		isTTY:      func() bool { return true },
		readNoEcho: func() ([]byte, error) { return nil, wantErr },
	}
	if _, _, err := p.readSecrets(); !errors.Is(err, wantErr) {
		t.Fatalf("expected wrapped error %v, got %v", wantErr, err)
	}
}

func TestSecretPrompt_PipedStdin(t *testing.T) {
	p := &secretPrompt{
		in:        strings.NewReader("my-pw\r\nmy-salt\r\n"),
		promptOut: io.Discard,
		isTTY:     func() bool { return false },
	}
	pw, salt, err := p.readSecrets()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pw != "my-pw" || salt != "my-salt" {
		t.Fatalf("got (%q, %q), want (%q, %q)", pw, salt, "my-pw", "my-salt")
	}

	// Second line without trailing newline is accepted.
	p = &secretPrompt{
		in:        strings.NewReader("pw-only-nl\nsalt-no-nl"),
		promptOut: io.Discard,
		isTTY:     func() bool { return false },
	}
	pw, salt, err = p.readSecrets()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pw != "pw-only-nl" || salt != "salt-no-nl" {
		t.Fatalf("got (%q, %q)", pw, salt)
	}

	// Empty stdin returns EOF error.
	p = &secretPrompt{
		in:        strings.NewReader("only-password\n"),
		promptOut: io.Discard,
		isTTY:     func() bool { return false },
	}
	if _, _, err := p.readSecrets(); err == nil {
		t.Fatalf("expected EOF error when passphrase line is missing")
	}
}

func TestCLI_DefaultAndInlineProduceIdenticalSeedAndAddress(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "mindwallet")
	build := exec.Command("go", "build", "-mod=readonly", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	// Default mode via piped stdin (does not echo secrets to stdout).
	cmdDefault := exec.Command(bin, "ethereum")
	cmdDefault.Stdin = strings.NewReader("TestPassword123\nTestPassphrase456\n")
	outDefaultBytes, err := cmdDefault.CombinedOutput()
	if err != nil {
		t.Fatalf("default mode failed: %v\n%s", err, outDefaultBytes)
	}
	outDefault := string(outDefaultBytes)
	if strings.Contains(outDefault, "TestPassword123") || strings.Contains(outDefault, "TestPassphrase456") {
		t.Fatalf("default mode must not echo secrets in output:\n%s", outDefault)
	}

	// Inline mode (for quick tests).
	cmdInline := exec.Command(bin, "ethereum", "TestPassword123", "TestPassphrase456")
	outInlineBytes, err := cmdInline.CombinedOutput()
	if err != nil {
		t.Fatalf("inline mode failed: %v\n%s", err, outInlineBytes)
	}
	outInline := string(outInlineBytes)

	extractLine := func(output, prefix string) string {
		for _, line := range strings.Split(output, "\n") {
			if strings.HasPrefix(line, prefix) {
				return strings.TrimSpace(line)
			}
		}
		t.Fatalf("missing %q in output:\n%s", prefix, output)
		return ""
	}

	seedDefault := extractLine(outDefault, "Seed: ")
	seedInline := extractLine(outInline, "Seed: ")
	if seedDefault != seedInline {
		t.Fatalf("seed mismatch: default=%q inline=%q", seedDefault, seedInline)
	}

	addrDefault := extractLine(outDefault, "Ethereum Address: ")
	addrInline := extractLine(outInline, "Ethereum Address: ")
	if addrDefault != addrInline {
		t.Fatalf("address mismatch: default=%q inline=%q", addrDefault, addrInline)
	}
}
