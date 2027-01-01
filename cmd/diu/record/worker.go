package record

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/yowainwright/diu/internal/core"
)

func runRecorderWorker(config *core.Config, _ *os.File, _ int) error {
	stop, err := recorderDeadline()
	if err != nil {
		return err
	}
	defer stop()
	payload, err := readRecorderPayload(os.Stdin)
	if err != nil {
		return err
	}
	payload = payloadWithDirectory(payload)
	if sendRecorderPayload(config.Daemon.SocketPath, payload) == nil {
		return nil
	}
	input := bytes.NewReader(payload)
	return recordFallbackExecution(config, input)
}

func payloadWithDirectory(payload []byte) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return payload
	}
	if !setPayloadDirectory(fields) {
		return payload
	}
	updated, err := json.Marshal(fields)
	fits := err == nil && len(updated) <= core.MaxRecorderPayloadBytes
	if fits {
		return updated
	}
	return payload
}

func setPayloadDirectory(fields map[string]json.RawMessage) bool {
	var record core.ExecutionRecord
	if err := json.Unmarshal(fields["kind"], &record.Kind); err != nil {
		return false
	}
	if directory, exists := fields["working_dir"]; exists {
		if err := json.Unmarshal(directory, &record.WorkingDir); err != nil {
			return false
		}
	}
	if !setLaunchDirectory(&record) {
		return false
	}
	directory, _ := json.Marshal(record.WorkingDir)
	fields["working_dir"] = directory
	return true
}

func setLaunchDirectory(record *core.ExecutionRecord) bool {
	needsDirectory := record.Kind == core.ExecutionKindLaunchAttempt && record.WorkingDir == ""
	if !needsDirectory {
		return false
	}
	dir, err := os.Getwd()
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	record.WorkingDir = dir
	return true
}

func recorderDeadline() (func(), error) {
	pid := os.Getpid()
	group, err := syscall.Getpgid(pid)
	invalidGroup := err != nil || group != pid
	if invalidGroup {
		return nil, fmt.Errorf("recorder requires a private process group")
	}
	timer := time.AfterFunc(core.RecorderTimeout, func() { _ = killRecorderGroup(pid) })
	return func() { timer.Stop() }, nil
}

func readRecorderPayload(input io.Reader) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(input, core.MaxRecorderPayloadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > core.MaxRecorderPayloadBytes {
		return nil, fmt.Errorf("recorder payload exceeds size limit")
	}
	return payload, nil
}

func sendRecorderPayload(socket string, payload []byte) error {
	connection, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = connection.Close() }()
	deadline := time.Now().Add(core.RecorderTimeout)
	if err := connection.SetWriteDeadline(deadline); err != nil {
		return err
	}
	return writeRecorderPayload(connection, payload)
}

func writeRecorderPayload(connection io.Writer, payload []byte) error {
	input := bytes.NewReader(payload)
	_, err := io.Copy(connection, input)
	return err
}
