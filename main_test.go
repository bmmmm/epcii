package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bmmmm/epcii/internal/qr"
	"github.com/bmmmm/epcii/internal/webapi"
)

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code = run(args, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestRunSVGOutput(t *testing.T) {
	code, out, errOut := runCLI(t,
		"--name", "ACME GmbH", "--iban", "DE02120300000000202051",
		"--amount", "580,00", "--text", "RE-1")
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	if !strings.HasPrefix(out, "<svg ") || !strings.Contains(out, "</svg>") {
		t.Errorf("stdout is not an SVG document: %.80q", out)
	}
	if errOut != "" {
		t.Errorf("unexpected stderr: %q", errOut)
	}
}

func TestRunValidationError(t *testing.T) {
	code, out, errOut := runCLI(t, "--name", "X", "--iban", "DE00123")
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if out != "" {
		t.Error("stdout must stay empty on validation errors")
	}
	if !strings.Contains(errOut, "IBAN") {
		t.Errorf("stderr should mention IBAN: %q", errOut)
	}
}

func TestRunMissingName(t *testing.T) {
	if code, _, _ := runCLI(t, "--iban", "DE02120300000000202051"); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

// TestRunHelp: asking for help is not bad usage.
func TestRunHelp(t *testing.T) {
	for _, flagName := range []string{"-h", "--help", "-help"} {
		code, out, errOut := runCLI(t, flagName)
		if code != 0 {
			t.Errorf("%s: exit %d, want 0", flagName, code)
		}
		if out != "" {
			t.Errorf("%s: stdout must stay empty, got %q", flagName, out)
		}
		if !strings.Contains(errOut, "usage: epcii") {
			t.Errorf("%s: usage missing from stderr: %q", flagName, errOut)
		}
	}
	// Every other parse error keeps exit 2.
	if code, _, _ := runCLI(t, "--no-such-flag"); code != 2 {
		t.Errorf("unknown flag: exit %d, want 2", code)
	}
}

func TestRunPositionalArgRejected(t *testing.T) {
	// Classic mistake: --text hallo welt (missing quotes around the value).
	code, _, errOut := runCLI(t, "--name", "X", "--iban", "DE02120300000000202051",
		"--text", "hallo", "welt")
	if code != 2 || !strings.Contains(errOut, "welt") {
		t.Errorf("exit %d, stderr %q — want 2 and the stray arg named", code, errOut)
	}
	if !strings.Contains(errOut, "quotes") {
		t.Errorf("stderr should hint at missing quotes: %q", errOut)
	}
}

func TestRunValueLookingLikeFlag(t *testing.T) {
	// --text without a value swallows the next flag as its value.
	code, _, errOut := runCLI(t, "--name", "X", "--iban", "DE02120300000000202051",
		"--text", "--term")
	if code != 2 || !strings.Contains(errOut, "--term") {
		t.Errorf("exit %d, stderr %q — want 2 naming the swallowed flag", code, errOut)
	}

	// The documented escape hatch keeps literal dashy values possible.
	code, out, errOut := runCLI(t, "--name", "X", "--iban", "DE02120300000000202051",
		"--text=--term")
	if code != 0 {
		t.Errorf("--text=--term should be accepted, got exit %d, stderr %q", code, errOut)
	}
	if !strings.HasPrefix(out, "<svg ") {
		t.Error("SVG expected on stdout")
	}
}

func TestRunDetails(t *testing.T) {
	code, out, errOut := runCLI(t,
		"--name", "Erika Mustermann", "--iban", "DE02 1203 0000 0000 2020 51",
		"--amount", "1,37", "--text", "hallo welt", "--details")
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	if !strings.HasPrefix(out, "<svg ") {
		t.Error("SVG still expected on stdout")
	}
	for _, want := range []string{
		"name:", "Erika Mustermann",
		"iban:", "DE02120300000000202051", // normalized, without spaces
		"amount:", "EUR1.37",
		"text:", "hallo welt",
		"QR version",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("details output missing %q:\n%s", want, errOut)
		}
	}
}

// TestRunDetailsRejectsEscape: --details is the verification aid, so a
// field carrying an ANSI escape must be refused before anything is printed,
// and no raw ESC byte may reach stderr (on a terminal it would rewrite the
// lines above it — e.g. the iban: line).
func TestRunDetailsRejectsEscape(t *testing.T) {
	code, out, errOut := runCLI(t,
		"--name", "Alice\x1b[31mEVIL", "--iban", "DE02120300000000202051", "--details")
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if out != "" {
		t.Error("stdout must stay empty when a field is refused")
	}
	if strings.ContainsRune(errOut, 0x1b) {
		t.Errorf("a raw ESC byte reached stderr: %q", errOut)
	}
	if !strings.Contains(errOut, "U+001B") {
		t.Errorf("the refusal must name the codepoint: %q", errOut)
	}
}

// TestPrintDetailsEscapesNonGraphic is the belt to the gate's braces: even
// with a payload the gate did not see, the details view renders anything
// that cannot be displayed as its \u escape instead of the raw byte.
func TestPrintDetailsEscapesNonGraphic(t *testing.T) {
	payload := "BCD\n002\n1\nSCT\n\nAlice\x1b[31mEVIL\u202E\nDE02120300000000202051"
	code, err := qr.EncodeM([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	printDetails(&buf, payload, code)
	got := buf.String()
	if strings.ContainsAny(got, "\x1b\u202E") {
		t.Errorf("details view carries a raw non-graphic character:\n%q", got)
	}
	if !strings.Contains(got, `Alice\u001B[31mEVIL\u202E`) {
		t.Errorf("details view must show the escapes readably:\n%s", got)
	}
	if !strings.Contains(got, "iban:           DE02120300000000202051") {
		t.Errorf("graphic text must pass through unchanged:\n%s", got)
	}
}

func TestRunPNGAndTerm(t *testing.T) {
	pngPath := filepath.Join(t.TempDir(), "out.png")
	code, out, errOut := runCLI(t,
		"--name", "ACME GmbH", "--iban", "DE02120300000000202051",
		"--png", pngPath, "--term")
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	data, err := os.ReadFile(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("\x89PNG")) {
		t.Error("written file is not a PNG")
	}
	if !strings.Contains(errOut, "\x1b[") {
		t.Error("terminal preview missing from stderr")
	}
	if !strings.HasPrefix(out, "<svg ") {
		t.Error("SVG still expected on stdout")
	}
}

// assertNoScratchFiles fails if the atomic PNG write left its scratch file behind.
func assertNoScratchFiles(t *testing.T, dir string) {
	t.Helper()
	leftovers, err := filepath.Glob(filepath.Join(dir, ".*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) > 0 {
		t.Errorf("scratch files left behind: %v", leftovers)
	}
}

func TestRunPNGWriteIsAtomic(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "out.png")
	code, _, errOut := runCLI(t,
		"--name", "ACME GmbH", "--iban", "DE02120300000000202051", "--png", pngPath)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	info, err := os.Stat(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		// A new file must get what os.Create would give under the caller's
		// umask — neither a private 0600 scratch mode nor a hardcoded 0644.
		ref, err := os.Create(filepath.Join(dir, "reference"))
		if err != nil {
			t.Fatal(err)
		}
		ref.Close()
		refInfo, err := os.Stat(ref.Name())
		if err != nil {
			t.Fatal(err)
		}
		if got, want := info.Mode().Perm(), refInfo.Mode().Perm(); got != want {
			t.Errorf("mode %04o, want %04o (os.Create under the current umask)", got, want)
		}
	}
	assertNoScratchFiles(t, dir)
}

func TestRunPNGKeepsExistingMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "out.png")
	if err := os.WriteFile(pngPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCLI(t,
		"--name", "ACME GmbH", "--iban", "DE02120300000000202051", "--png", pngPath)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	info, err := os.Stat(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("replacing a 0600 file must keep 0600, got %04o", perm)
	}
	assertNoScratchFiles(t, dir)
}

func TestRunPNGWritesThroughSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real.png")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.png")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCLI(t,
		"--name", "ACME GmbH", "--iban", "DE02120300000000202051", "--png", link)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink must survive; Lstat: %v, mode %v", err, info.Mode())
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("\x89PNG")) {
		t.Error("the PNG must be written through the symlink into its target")
	}
	assertNoScratchFiles(t, dir)
}

func TestRunPNGFailedWriteKeepsExistingFile(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "out.png")
	existing := []byte("\x89PNG previous rendering — must survive a failed write\n")
	if err := os.WriteFile(pngPath, existing, 0o644); err != nil {
		t.Fatal(err)
	}

	restore := encodePNG
	encodePNG = func(io.Writer, [][]bool, int) error {
		return errors.New("encoder blew up mid-write")
	}
	t.Cleanup(func() { encodePNG = restore })

	code, out, errOut := runCLI(t,
		"--name", "ACME GmbH", "--iban", "DE02120300000000202051", "--png", pngPath)
	if code != 1 || errOut == "" {
		t.Errorf("exit %d, stderr %q — want 1 with an error message", code, errOut)
	}
	if out != "" {
		t.Error("stdout must stay empty when the PNG write fails")
	}
	got, err := os.ReadFile(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, existing) {
		t.Errorf("existing file was clobbered: %q", got)
	}
	assertNoScratchFiles(t, dir)
}

// TestRunPNGScratchNameUnpredictable: the scratch file used to be
// .<name>.<pid>.tmp — guessable, so a file planted under that name made
// every --png into the directory fail with "file exists", and in a
// non-sticky shared directory it marked the window between close and
// rename. A decoy under the old name must neither block the write nor be
// touched by it.
func TestRunPNGScratchNameUnpredictable(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "out.png")
	decoy := filepath.Join(dir, fmt.Sprintf(".out.png.%d.tmp", os.Getpid()))
	if err := os.WriteFile(decoy, []byte("planted"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCLI(t,
		"--name", "ACME GmbH", "--iban", "DE02120300000000202051", "--png", pngPath)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s — a decoy scratch file must not block the write", code, errOut)
	}
	data, err := os.ReadFile(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("\x89PNG")) {
		t.Error("written file is not a PNG")
	}
	if got, err := os.ReadFile(decoy); err != nil || string(got) != "planted" {
		t.Errorf("the decoy must survive untouched: %q, %v", got, err)
	}
	if err := os.Remove(decoy); err != nil {
		t.Fatal(err)
	}
	assertNoScratchFiles(t, dir)
}

func TestRunPNGUnwritablePath(t *testing.T) {
	code, _, errOut := runCLI(t,
		"--name", "X", "--iban", "DE02120300000000202051",
		"--png", filepath.Join(t.TempDir(), "missing-dir", "out.png"))
	if code != 1 || errOut == "" {
		t.Errorf("exit %d, stderr %q — want 1 with an error message", code, errOut)
	}
}

// TestRunVersionFlag pins the one non-SVG use of stdout: the version line.
func TestRunVersionFlag(t *testing.T) {
	restore := version
	version = "v1.2.3"
	t.Cleanup(func() { version = restore })

	code, out, errOut := runCLI(t, "--version")
	if code != 0 || out != "v1.2.3\n" || errOut != "" {
		t.Errorf("exit %d, stdout %q, stderr %q — want 0 and only the version line on stdout", code, out, errOut)
	}
}

// TestCLIAndWebParity: the web version is the CLI. Hostile and edge inputs go
// through run() and webapi.Generate(); both accept or both refuse, and what
// both accept renders the same SVG.
func TestCLIAndWebParity(t *testing.T) {
	const iban = "DE02120300000000202051"
	cases := map[string]struct {
		in     webapi.Input
		accept bool
	}{
		"valid, minimal": {webapi.Input{Name: "ACME GmbH", IBAN: iban}, true},
		"valid, full": {webapi.Input{Name: "Erika Mustermann", IBAN: iban, BIC: "COBADEFFXXX",
			Amount: "12,50", Purpose: "GDDS", Ref: "RF18539007547034", Info: "thanks"}, true},
		"whitespace-only text":     {webapi.Input{Name: "X", IBAN: iban, Ref: "X", Text: " \u00a0"}, true},
		"NBSP in BIC":              {webapi.Input{Name: "X", IBAN: iban, BIC: "COBA\u00a0DEFF"}, true},
		"U+FFFD in name":           {webapi.Input{Name: "A\ufffdB", IBAN: iban}, false},
		"U+2028 in text":           {webapi.Input{Name: "X", IBAN: iban, Text: "a\u2028b"}, false},
		"combining-mark-only name": {webapi.Input{Name: "\u0301", IBAN: iban}, false},
		"over-long name":           {webapi.Input{Name: strings.Repeat("a", 71), IBAN: iban}, false},
		"bad IBAN checksum":        {webapi.Input{Name: "X", IBAN: "DE02120300000000202052"}, false},
	}
	for name, tc := range cases {
		// The --flag=value form keeps every value literal.
		code, out, errOut := runCLI(t,
			"--name="+tc.in.Name, "--iban="+tc.in.IBAN, "--bic="+tc.in.BIC,
			"--amount="+tc.in.Amount, "--purpose="+tc.in.Purpose, "--ref="+tc.in.Ref,
			"--text="+tc.in.Text, "--info="+tc.in.Info)
		web := webapi.Generate(tc.in)

		wantCode := 2
		if tc.accept {
			wantCode = 0
		}
		if code != wantCode {
			t.Errorf("%s: CLI exit %d, want %d, stderr %q", name, code, wantCode, errOut)
		}
		if accepted := web.Error == ""; accepted != tc.accept {
			t.Errorf("%s: web accepted=%v, want %v, error %q", name, accepted, tc.accept, web.Error)
		}
		if out != web.SVG {
			t.Errorf("%s: CLI stdout (%d bytes) differs from web SVG (%d bytes)", name, len(out), len(web.SVG))
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("stdout is gone") }

// TestRunStdoutWriteFailure: a lost SVG is an I/O failure, exit 1.
func TestRunStdoutWriteFailure(t *testing.T) {
	var errOut bytes.Buffer
	code := run([]string{"--name", "X", "--iban", "DE02120300000000202051"}, failingWriter{}, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "stdout is gone") {
		t.Errorf("exit %d, stderr %q — want 1 naming the write error", code, errOut.String())
	}
}

// TestRunPreviewsLeaveStdoutUnchanged: --term and --details add to stderr
// only; stdout is byte for byte the plain run's SVG.
func TestRunPreviewsLeaveStdoutUnchanged(t *testing.T) {
	args := []string{"--name", "ACME GmbH", "--iban", "DE02120300000000202051", "--amount", "1,37"}
	code, plain, errOut := runCLI(t, args...)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	code, got, errOut := runCLI(t, append(args, "--term", "--details")...)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut)
	}
	if got != plain {
		t.Errorf("stdout changed with --term --details: %d bytes, plain run %d bytes", len(got), len(plain))
	}
}
