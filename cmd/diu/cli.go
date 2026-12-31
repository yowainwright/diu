package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yowainwright/diu/internal/core"
	"github.com/yowainwright/diu/internal/dx"
	"github.com/yowainwright/diu/internal/storage"
)

type command = dx.Command

type flag = dx.Flag

type browserTerminal struct {
	file    *os.File
	state   string
	ctx     context.Context
	stop    context.CancelFunc
	resizes chan os.Signal
	rows    int
	columns int
}

var errBrowserIdle = errors.New("waiting for browser key")
var errBrowserResize = errors.New("terminal resized")

func startBrowserTerminal() (*browserTerminal, error) {
	if !isTerminal() {
		return nil, nil
	}
	state, err := browserStty(os.Stdin, "-g")
	if err != nil {
		return nil, err
	}
	terminal := &browserTerminal{file: os.Stdin, state: state}
	if err := terminal.resume(); err != nil {
		return nil, errors.Join(err, terminal.restore())
	}
	return terminal, nil
}

func browserStty(file *os.File, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	var stdout, stderr strings.Builder
	runner := dx.NewRunner(file, &stdout, &stderr)
	if err := runner.Run(ctx, "/bin/stty", args...); err != nil {
		return "", fmt.Errorf("configure browser terminal: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (t *browserTerminal) resume() error {
	if t == nil {
		return nil
	}
	t.ctx, t.stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	t.resizes = make(chan os.Signal, 1)
	signal.Notify(t.resizes, syscall.SIGWINCH)
	t.rows = 0
	_, err := browserStty(t.file, "-icanon", "-echo", "min", "1", "time", "0")
	return err
}

func (t *browserTerminal) restore() error {
	if t == nil {
		return nil
	}
	_, err := browserStty(t.file, t.state)
	signal.Stop(t.resizes)
	t.stop()
	return err
}

func (t *browserTerminal) dimensions() (int, int) {
	const defaultRows, defaultColumns = 24, 80
	if t == nil {
		return defaultRows, defaultColumns
	}
	if t.rows > 0 {
		return t.rows, t.columns
	}
	value, _ := browserStty(t.file, "size")
	var rows, columns int
	_, err := fmt.Sscan(value, &rows, &columns)
	isInvalid := err != nil || min(rows, columns) < 1
	if isInvalid {
		rows, columns = defaultRows, defaultColumns
	}
	t.rows, t.columns = rows, columns
	return rows, columns
}

func (t *browserTerminal) Read(p []byte) (int, error) {
	if err := t.ctx.Err(); err != nil {
		return 0, err
	}
	select {
	case <-t.resizes:
		t.rows = 0
		return 0, errBrowserResize
	default:
	}
	isReady, err := browserInputReady(t.file, 100*time.Millisecond)
	if err != nil {
		return 0, err
	}
	if !isReady {
		return 0, errBrowserIdle
	}
	return t.file.Read(p[:1])
}

func browserInputReady(file *os.File, wait time.Duration) (bool, error) {
	fd, readSet, err := browserReadSet(file)
	if err != nil {
		return false, err
	}
	timeout := syscall.NsecToTimeval(wait.Nanoseconds())
	if err := selectBrowserInput(fd+1, readSet, &timeout); err != nil {
		if errors.Is(err, syscall.EINTR) {
			return false, nil
		}
		return false, fmt.Errorf("wait for browser input: %w", err)
	}
	wordBits := 8 * binary.Size(readSet.Bits[0])
	readyBits := readSet.Bits[fd/wordBits]
	return readyBits != 0, nil
}

func browserReadSet(file *os.File) (int, *syscall.FdSet, error) {
	fd := int(file.Fd())
	readSet := &syscall.FdSet{}
	wordBits := 8 * binary.Size(readSet.Bits[0])
	isInvalid := fd < 0 || fd >= len(readSet.Bits)*wordBits
	if isInvalid {
		return 0, nil, errors.New("browser input descriptor is out of range")
	}
	readSet.Bits[fd/wordBits] = 1 << (fd % wordBits)
	return fd, readSet, nil
}

func (t *browserTerminal) discardInput() error {
	if t == nil {
		return nil
	}
	for {
		isReady, err := browserInputReady(t.file, 0)
		if err != nil {
			return err
		}
		if !isReady {
			return nil
		}
		var pending [256]byte
		if _, err := t.file.Read(pending[:]); err != nil {
			return err
		}
	}
}

func readBrowserKey(reader *bufio.Reader) (string, error) {
	value, err := readBrowserRune(reader)
	if err != nil {
		return "", err
	}
	if value == '\x1b' {
		return readBrowserEscape(reader)
	}
	return browserRuneKey(value), nil
}

func readBrowserRune(reader *bufio.Reader) (rune, error) {
	for size := 1; ; {
		prefix, err := reader.Peek(size)
		if errors.Is(err, errBrowserIdle) {
			continue
		}
		truncated := errors.Is(err, io.EOF) && len(prefix) > 0
		canDecode := truncated || utf8.FullRune(prefix)
		if canDecode {
			value, width := utf8.DecodeRune(prefix)
			_, err := reader.Discard(width)
			return value, err
		}
		if err != nil {
			return 0, err
		}
		size++
	}
}

func browserRuneKey(value rune) string {
	switch value {
	case '\r', '\n':
		return "enter"
	case '\x7f', '\x08':
		return "backspace"
	case '\x03', '\x04':
		return "quit"
	}
	if unicode.IsControl(value) {
		return ""
	}
	return string(value)
}

func readBrowserEscape(reader *bufio.Reader) (string, error) {
	first, err := readEscapeByte(reader)
	isIncomplete := errors.Is(err, io.EOF) || errors.Is(err, errBrowserIdle)
	if isIncomplete {
		return "escape", nil
	}
	if err != nil {
		return "", err
	}
	isUnknown := first != '[' && first != 'O'
	if isUnknown {
		return "escape", reader.UnreadByte()
	}
	return readBrowserSequence(reader)
}

func readEscapeByte(reader *bufio.Reader) (byte, error) {
	for {
		value, err := reader.ReadByte()
		if !errors.Is(err, errBrowserResize) {
			return value, err
		}
	}
}

func readBrowserSequence(reader *bufio.Reader) (string, error) {
	sequence := ""
	for len(sequence) < 8 {
		value, err := readBrowserSequenceByte(reader)
		if err != nil {
			return incompleteBrowserSequence(err)
		}
		sequence += string(value)
		isFinal := value >= 0x40 && value <= 0x7e
		if isFinal {
			return browserSequenceKey(sequence), nil
		}
	}
	return "", nil
}

func incompleteBrowserSequence(err error) (string, error) {
	if errors.Is(err, errBrowserIdle) {
		return "escape", nil
	}
	if errors.Is(err, io.EOF) {
		return "", nil
	}
	return "", err
}

func readBrowserSequenceByte(reader *bufio.Reader) (byte, error) {
	const maxIdleReads = 3
	for range maxIdleReads {
		value, err := readEscapeByte(reader)
		if !errors.Is(err, errBrowserIdle) {
			return value, err
		}
	}
	return 0, errBrowserIdle
}

func browserSequenceKey(sequence string) string {
	switch sequence {
	case "A":
		return "up"
	case "B":
		return "down"
	case "C":
		return "right"
	case "D":
		return "left"
	case "5~":
		return "pageup"
	case "6~":
		return "pagedown"
	default:
		return ""
	}
}

func addReportFormatFlag(cmd *command) {
	var format string
	cmd.Flags().StringVarP(&format, "format", "f", formatTable, "Output format (table, json)")
}

func printJSON(value any) error {
	enc := json.NewEncoder(cliOutput().Stdout())
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func validateReportFormat(cmd *command) error {
	return validateOutputFormat(flagString(cmd, "format"), formatTable, formatJSON)
}

func validateOutputFormat(format string, allowed ...string) error {
	if slices.Contains(allowed, format) {
		return nil
	}
	return fmt.Errorf("invalid --format %q: expected %s", format, strings.Join(allowed, ", "))
}

func validateResultCount(name string, count int) error {
	if count < 0 {
		return fmt.Errorf("--%s must be non-negative", name)
	}
	return nil
}

func validateListFlags(cmd *command) error {
	format := flagString(cmd, "format")
	if err := validateOutputFormat(format, formatTable, formatJSON, formatCSV); err != nil {
		return err
	}
	return validateResultCount("limit", flagInt(cmd, "limit"))
}

func coreVersion() string {
	if isDefaultVersion(version) {
		return core.CurrentVersion()
	}
	return version
}

func isDefaultVersion(value string) bool {
	if value == "" {
		return true
	}
	return value == "dev"
}

func versionString() string {
	return fmt.Sprintf("diu %s (commit %s, built %s)", coreVersion(), commit, date)
}

const (
	formatTable    = "table"
	formatJSON     = "json"
	formatCSV      = "csv"
	commandTimeout = 2 * time.Minute
)

func cliOutput() *dx.Out {
	return dx.TerminalOut()
}

func openStore() (*storage.JSONStorage, error) {
	config, err := core.LoadConfig("")
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	store, err := storage.NewJSONStorage(config)
	if err != nil {
		return nil, fmt.Errorf("failed to open storage: %w", err)
	}
	return store, nil
}

func closeStore(store storage.Storage) {
	if err := store.Close(); err != nil {
		cliOutput().Status(dx.Error, fmt.Sprintf("failed to close storage: %v", err))
	}
}

func closeStoreDuringActivity(store storage.Storage, activity *dx.Activity) {
	if err := store.Close(); err != nil {
		activity.Notice(dx.Error, fmt.Sprintf("failed to close storage: %v", err))
	}
}

func isTerminal() bool {
	return cliOutput().CanPrompt()
}

func flagString(cmd *command, name string) string {
	value, _ := cmd.Flags().GetString(name)
	return value
}

func flagInt(cmd *command, name string) int {
	value, _ := cmd.Flags().GetInt(name)
	return value
}

func flagBool(cmd *command, name string) bool {
	value, _ := cmd.Flags().GetBool(name)
	return value
}

func parseDuration(s string) (time.Duration, error) {
	if strings.HasSuffix(s, "d") {
		return parseDurationUnit(s, "d", 24*time.Hour)
	}

	if strings.HasSuffix(s, "w") {
		week := 7 * 24 * time.Hour
		return parseDurationUnit(s, "w", week)
	}

	if strings.HasSuffix(s, "mo") {
		month := 30 * 24 * time.Hour
		return parseDurationUnit(s, "mo", month)
	}

	return time.ParseDuration(s)
}

func parseDurationUnit(s, suffix string, unit time.Duration) (time.Duration, error) {
	count, err := strconv.Atoi(strings.TrimSuffix(s, suffix))
	if err != nil {
		return 0, err
	}
	duration := time.Duration(count) * unit
	return duration, nil
}

type styleguideToneSample struct {
	name string
	tone dx.Tone
	text string
}

func commandStyleguideOutput(cmd *command) *dx.Out {
	stdout := writerWithFallback(cmd.Output, os.Stdout)
	stderr := writerWithFallback(cmd.ErrorOutput, os.Stderr)
	return dx.NewOut(stdout, stderr, os.Stdin)
}

func writerWithFallback(writer io.Writer, fallback io.Writer) io.Writer {
	if writer != nil {
		return writer
	}
	return fallback
}

func renderStyleguide(out *dx.Out) {
	out.Println(out.StyleData(dx.Accent, "DIU Styleguide"))
	printStyleguideTones(out)
	printStyleguideStatuses(out)
	printStyleguideTable(out)
	printStyleguideProgress(out)
}

func printStyleguideTones(out *dx.Out) {
	out.Println()
	out.Println(out.StyleData(dx.Muted, "Tones"))
	for _, sample := range styleguideToneSamples() {
		out.Printf("  %-8s %s\n", sample.name, out.StyleData(sample.tone, sample.text))
	}
}

func styleguideToneSamples() []styleguideToneSample {
	return []styleguideToneSample{
		{name: "Accent", tone: dx.Accent, text: "section title"},
		{name: "Success", tone: dx.Success, text: "ready"},
		{name: "Warning", tone: dx.Warning, text: "attention"},
		{name: "Error", tone: dx.Error, text: "failed"},
		{name: "Info", tone: dx.Info, text: "detail"},
		{name: "Muted", tone: dx.Muted, text: "metadata"},
	}
}

func printStyleguideStatuses(out *dx.Out) {
	out.Println()
	out.Println(out.StyleData(dx.Muted, "Status"))
	out.Printf("  %s setup complete\n", out.StyleData(dx.Success, "[ok]"))
	out.Printf("  %s using fallback\n", out.StyleData(dx.Warning, "[!]"))
	out.Printf("  %s failed check\n", out.StyleData(dx.Error, "[x]"))
	out.Printf("  %s scanned packages\n", out.StyleData(dx.Info, "[i]"))
}

func printStyleguideTable(out *dx.Out) {
	out.Println()
	out.Println(out.StyleData(dx.Muted, "Table"))
	headers := []string{out.StyleData(dx.Accent, "FIELD"), out.StyleData(dx.Accent, "VALUE")}
	rows := styleguideTableRows(out)
	out.Println(dx.Table(headers, rows))
}

func styleguideTableRows(out *dx.Out) [][]string {
	return [][]string{
		{out.StyleData(dx.Muted, "Storage"), out.StyleData(dx.Success, "ready")},
		{out.StyleData(dx.Muted, "Daemon"), out.StyleData(dx.Warning, "not running")},
		{out.StyleData(dx.Muted, "Latest"), out.StyleData(dx.Info, "npm install eslint")},
	}
}

func printStyleguideProgress(out *dx.Out) {
	out.Println()
	out.Println(out.StyleData(dx.Muted, "Progress"))
	out.Println("  " + out.StyleData(dx.Info, dx.Progress(6, 10, 20)))
}
