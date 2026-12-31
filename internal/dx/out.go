package dx

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"unicode"
)

type Tone uint8

const (
	Plain Tone = iota
	Accent
	Success
	Warning
	Error
	Info
	Muted
	Highlight
	Link
	White
)

type Out struct {
	stdout io.Writer
	stderr io.Writer
	stdin  io.Reader
	mu     sync.Mutex
}

func NewOut(stdout, stderr io.Writer, stdin io.Reader) *Out {
	return &Out{
		stdout: writerOrDiscard(stdout),
		stderr: writerOrDiscard(stderr),
		stdin:  readerOrEmpty(stdin),
	}
}

func TerminalOut() *Out {
	return NewOut(os.Stdout, os.Stderr, os.Stdin)
}

func (o *Out) Printf(format string, args ...any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintf(o.stdout, format, args...)
}

func (o *Out) Println(args ...any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintln(o.stdout, args...)
}

func (o *Out) UI(text string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprint(o.stderr, text)
}

func (o *Out) UIPrintf(format string, args ...any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintf(o.stderr, format, args...)
}

func (o *Out) UILine(args ...any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintln(o.stderr, args...)
}

func (o *Out) Status(tone Tone, message string) {
	prefix := Paint(o.stderr, tone, statusPrefix(tone))
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = fmt.Fprintf(o.stderr, "%s %s\n", prefix, message)
}

func (o *Out) StyleData(tone Tone, text string) string {
	return Paint(o.stdout, tone, text)
}

func (o *Out) UIStyle(tone Tone, text string) string {
	return Paint(o.stderr, tone, text)
}

func (o *Out) Stdout() io.Writer {
	return o.stdout
}

func (o *Out) Stderr() io.Writer {
	return o.stderr
}

func (o *Out) Stdin() io.Reader {
	return o.stdin
}

func (o *Out) CanPrompt() bool {
	outsideCI := os.Getenv("CI") == ""
	standardTerminal := os.Getenv("TERM") != "dumb"
	canPromptInEnv := outsideCI && standardTerminal
	if !canPromptInEnv {
		return false
	}
	return IsTerminal(o.stdin) && IsTerminal(o.stderr)
}

func Hyperlink(w io.Writer, label, target string) string {
	target = HTTPURL(target)
	if target == "" {
		return label
	}
	useLink := interactiveOutput(w) || colorEnabled(w)
	if !useLink {
		return label
	}
	styled := Paint(w, Link, label)
	return fmt.Sprintf("\x1b]8;;%s\x1b\\%s\x1b]8;;\x1b\\", target, styled)
}

func HTTPURL(target string) string {
	hasControls := strings.IndexFunc(target, unicode.IsControl) >= 0
	if hasControls {
		return ""
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return ""
	}
	isWebScheme := parsed.Scheme == "https" || parsed.Scheme == "http"
	hasHost := parsed.Hostname() != ""
	hasCredentials := parsed.User != nil
	valid := isWebScheme && hasHost && !hasCredentials
	if !valid {
		return ""
	}
	return parsed.String()
}

func Paint(w io.Writer, tone Tone, text string) string {
	plainTone := tone == Plain
	useColor := colorEnabled(w)
	returnPlain := plainTone || !useColor
	if returnPlain {
		return text
	}
	code := toneCode(tone)
	if code == "" {
		return text
	}
	styled := "\x1b[" + code + "m" + text + "\x1b[0m"
	return styled
}

func SelectedRow(w io.Writer, row string) string {
	if !colorEnabled(w) {
		return row
	}
	const background = "\x1b[48;5;238m"
	highlighted := strings.ReplaceAll(row, ansiReset, ansiReset+background)
	styled := background + highlighted + ansiReset
	return styled
}

func IsTerminal(value any) bool {
	file, ok := value.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	nullInfo, err := os.Stat(os.DevNull)
	if err != nil {
		return true
	}
	isDevNull := os.SameFile(info, nullInfo)
	return !isDevNull
}

func colorEnabled(w io.Writer) bool {
	colorAllowed := os.Getenv("NO_COLOR") == ""
	standardTerminal := os.Getenv("TERM") != "dumb"
	useColorInEnv := colorAllowed && standardTerminal
	if !useColorInEnv {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DIU_COLOR"))) {
	case "always":
		return true
	case "never":
		return false
	}
	return interactiveOutput(w)
}

func interactiveOutput(w io.Writer) bool {
	interactiveEnv := os.Getenv("TERM") != "dumb" && os.Getenv("CI") == ""
	return interactiveEnv && IsTerminal(w)
}

func animationEnabled(w io.Writer) bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DIU_ACTIVITY"))) {
	case "always":
		return true
	case "never":
		return false
	}
	isCI := os.Getenv("CI") != ""
	canAnimate := !isCI && IsTerminal(w)
	return canAnimate
}

func toneCode(tone Tone) string {
	switch tone {
	case Accent:
		return "1;36"
	case Success:
		return "32"
	case Warning:
		return "33"
	case Error:
		return "31"
	case Info:
		return "36"
	case Muted:
		return "2"
	default:
		return accentToneCode(tone)
	}
}

func accentToneCode(tone Tone) string {
	switch tone {
	case Highlight:
		return "38;5;183"
	case Link:
		return "38;2;255;105;180"
	case White:
		return "97"
	default:
		return ""
	}
}

func statusPrefix(tone Tone) string {
	switch tone {
	case Success:
		return "[ok]"
	case Warning:
		return "[!]"
	case Error:
		return "[x]"
	case Info:
		return "[i]"
	default:
		return "[>]"
	}
}

func writerOrDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

func readerOrEmpty(r io.Reader) io.Reader {
	if r == nil {
		return strings.NewReader("")
	}
	return r
}
