//go:build windows

package vmutils

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	hcs "github.com/Microsoft/hcsshim/internal/hcs/v2"
	"github.com/Microsoft/hcsshim/internal/log"
	"github.com/Microsoft/hcsshim/internal/logfields"

	"github.com/sirupsen/logrus"
	"golang.org/x/sys/windows"
)

const (
	// These limits are applied before guest-controlled JSON is unmarshaled.
	maxGCSLogRecordSize        = 1 << 20
	maxGCSLogDiscardSize       = 4 << 20
	maxGCSLogTerminationOutput = 64 << 10
	gcsLogDiscardTimeout       = 5 * time.Second
)

// OutputHandler processes the output stream from a program running in a UVM (Utility VM).
// It is responsible for reading, parsing, and handling the output data.
type OutputHandler func(io.Reader)

// OutputHandlerCreator is a factory function that creates an OutputHandler for a specific VM.
// It takes a VM ID and returns a configured OutputHandler for that VM's output.
type OutputHandlerCreator func(string) OutputHandler

// Ensure ParseGCSLogrus implements the OutputHandlerCreator type.
var _ OutputHandlerCreator = ParseGCSLogrus

// ParseGCSLogrus creates an OutputHandler that parses and logs GCS (Guest Compute Service) output.
// It processes JSON-formatted log entries from the GCS and forwards them to the host's logging system.
//
// The handler performs the following operations:
//   - Decodes JSON log entries from the GCS output stream
//   - Enriches each log entry with VM-specific metadata (VM ID and timestamp)
//   - Handles error conditions including disconnections and malformed input
//   - Captures and logs panic stacks or other non-JSON output from GCS termination
//
// Parameters:
//   - vmID: The unique identifier of the VM whose logs are being processed
//
// Returns:
//   - OutputHandler: A configured handler function for processing the VM's log stream
func ParseGCSLogrus(vmID string) OutputHandler {
	return func(r io.Reader) {
		br := bufio.NewReader(r)

		// Duplicate the base logger to avoid interfering with other log operations
		e := log.L.Dup()
		fields := e.Data

		for {
			// Clear fields from previous iteration
			clear(fields)

			record, err := readGCSLogRecord(br, r)
			if err != nil {
				var oversized *gcsLogRecordTooLargeError
				if errors.As(err, &oversized) && oversized.recovered() {
					logrus.WithFields(logrus.Fields{
						logfields.UVMID: vmID,
						"limit":         maxGCSLogRecordSize,
						"discarded":     oversized.discarded,
					}).Warn("gcs log record too large; discarded")
					continue
				}

				if oversized == nil && len(record) == 0 &&
					(errors.Is(err, io.EOF) || hcs.IsAny(err, windows.WSAECONNABORTED, windows.WSAECONNRESET)) {
					return
				}

				var rest []byte
				var restTruncated bool
				if oversized == nil {
					rest, restTruncated = readGCSLogTerminationOutput(br, r, len(record))
				}
				termination, truncated := boundedGCSLogTerminationOutput(record, rest)
				truncated = truncated || restTruncated
				diagnosticFields := logrus.Fields{
					logfields.UVMID: vmID,
				}
				errorText, errorTruncated := boundedGCSLogError(err)
				diagnosticFields[logrus.ErrorKey] = errorText
				if oversized != nil {
					diagnosticFields["limit"] = maxGCSLogRecordSize
					diagnosticFields["discarded"] = oversized.discarded
				}
				if truncated || errorTruncated {
					diagnosticFields["truncated"] = true
				}
				if len(termination) != 0 {
					diagnosticFields["stderr"] = string(termination)
				}
				logrus.WithFields(diagnosticFields).Error("gcs terminated")
				return
			}

			// Only within-limit records reach JSON unmarshalling.
			gcsEntry := GCSLogEntry{Fields: fields}
			if err := json.Unmarshal(record, &gcsEntry); err != nil {
				diagnostic, truncated := boundedGCSLogTerminationOutput(record, nil)
				errorText, errorTruncated := boundedGCSLogError(err)
				logFields := logrus.Fields{
					logfields.UVMID: vmID,
					logrus.ErrorKey: errorText,
				}
				if truncated || errorTruncated {
					logFields["truncated"] = true
				}
				if len(diagnostic) != 0 {
					logFields["stderr"] = string(diagnostic)
				}
				logrus.WithFields(logFields).Error("gcs log read")
				continue
			}

			// Enrich log entry with VM metadata
			fields[logfields.UVMID] = vmID
			fields["vm.time"] = gcsEntry.Time

			// Forward the log entry to the host logger with original level and message
			e.Log(gcsEntry.Level, gcsEntry.Message)
		}
	}
}

type gcsLogRecordTooLargeError struct {
	discarded int64
	err       error
}

func (e *gcsLogRecordTooLargeError) Error() string {
	if e.err != nil {
		return fmt.Sprintf("gcs log record exceeded %d bytes: %v", maxGCSLogRecordSize, e.err)
	}
	return fmt.Sprintf("gcs log record exceeded %d bytes", maxGCSLogRecordSize)
}

func (e *gcsLogRecordTooLargeError) Unwrap() error {
	return e.err
}

func (e *gcsLogRecordTooLargeError) recovered() bool {
	return e.err == nil
}

type gcsLogJSONState struct {
	depth    int
	inString bool
	escaped  bool
}

func (s *gcsLogJSONState) consume(b byte) bool {
	if s.inString {
		switch {
		case s.escaped:
			s.escaped = false
		case b == '\\':
			s.escaped = true
		case b == '"':
			s.inString = false
		}
		return false
	}

	switch b {
	case '"':
		s.inString = true
	case '{', '[':
		s.depth++
	case '}', ']':
		s.depth--
	}
	return s.depth == 0
}

func readGCSLogRecord(br *bufio.Reader, r io.Reader) ([]byte, error) {
	leadingWhitespace := 0
	for {
		b, err := br.ReadByte()
		if err != nil {
			return nil, err
		}
		switch b {
		case ' ', '\t', '\r', '\n':
			leadingWhitespace++
			if leadingWhitespace == maxGCSLogRecordSize {
				discarded, discardErr := discardGCSLogWhitespace(br, r)
				return nil, &gcsLogRecordTooLargeError{
					discarded: int64(leadingWhitespace) + discarded,
					err:       discardErr,
				}
			}
		case '{':
			state := gcsLogJSONState{depth: 1}
			return readGCSLogObject(br, r, state, b)
		default:
			if err := br.UnreadByte(); err != nil {
				return nil, err
			}
			return nil, errors.New("gcs output is not a JSON object")
		}
	}
}

func discardGCSLogWhitespace(br *bufio.Reader, r io.Reader) (int64, error) {
	clearDeadline, err := setGCSLogReadDeadline(r)
	if err != nil {
		return 0, err
	}
	defer clearDeadline()

	var discarded int64
	for {
		if discarded >= maxGCSLogDiscardSize {
			return discarded, fmt.Errorf("exceeded discard limit of %d bytes", maxGCSLogDiscardSize)
		}
		b, err := br.ReadByte()
		if err != nil {
			return discarded, err
		}
		discarded++
		switch b {
		case ' ', '\t', '\r', '\n':
		default:
			return discarded, br.UnreadByte()
		}
	}
}

func readGCSLogObject(br *bufio.Reader, r io.Reader, state gcsLogJSONState, first byte) ([]byte, error) {
	record := make([]byte, 1, 4<<10)
	record[0] = first

	for {
		if len(record) == maxGCSLogRecordSize {
			discarded, discardErr := discardGCSLogRecord(br, r, &state)
			return nil, &gcsLogRecordTooLargeError{
				discarded: discarded,
				err:       discardErr,
			}
		}

		b, err := br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return record, err
		}
		complete := state.consume(b)
		record = append(record, b)
		if complete {
			return record, nil
		}
	}
}

func discardGCSLogRecord(br *bufio.Reader, r io.Reader, state *gcsLogJSONState) (int64, error) {
	clearDeadline, err := setGCSLogReadDeadline(r)
	if err != nil {
		return 0, err
	}
	defer clearDeadline()

	var discarded int64
	for {
		if discarded >= maxGCSLogDiscardSize {
			return discarded, fmt.Errorf("exceeded discard limit of %d bytes", maxGCSLogDiscardSize)
		}

		b, err := br.ReadByte()
		discarded++
		if err != nil {
			return discarded, err
		}
		if state.consume(b) {
			return discarded, nil
		}
	}
}

func readGCSLogTerminationOutput(br *bufio.Reader, r io.Reader, prefixLen int) ([]byte, bool) {
	if prefixLen >= maxGCSLogTerminationOutput {
		return nil, true
	}
	clearDeadline, err := setGCSLogReadDeadline(r)
	if err != nil {
		return nil, true
	}
	defer clearDeadline()

	remaining := maxGCSLogTerminationOutput - prefixLen
	if remaining < 0 {
		remaining = 0
	}
	data, err := io.ReadAll(io.LimitReader(br, int64(remaining)+1))
	truncated := len(data) > remaining || err != nil
	if len(data) > remaining {
		data = data[:remaining]
	}
	if err != nil && len(data) == 0 {
		return nil, truncated
	}
	return data, truncated
}

func boundedGCSLogTerminationOutput(prefix, rest []byte) ([]byte, bool) {
	total := len(prefix) + len(rest)
	data := make([]byte, 0, min(maxGCSLogTerminationOutput, total))
	prefixBytes := min(len(prefix), cap(data))
	data = append(data, prefix[:prefixBytes]...)
	restBytes := min(len(rest), cap(data)-len(data))
	data = append(data, rest[:restBytes]...)
	truncated := total > len(data)
	return bytes.TrimSpace(data), truncated
}

func boundedGCSLogError(err error) (string, bool) {
	text := err.Error()
	if len(text) <= maxGCSLogTerminationOutput {
		return text, false
	}
	return text[:maxGCSLogTerminationOutput], true
}

func setGCSLogReadDeadline(r io.Reader) (func(), error) {
	deadlineReader, ok := r.(interface {
		SetReadDeadline(time.Time) error
	})
	if !ok {
		return func() {}, nil
	}
	if err := deadlineReader.SetReadDeadline(time.Now().Add(gcsLogDiscardTimeout)); err != nil {
		return func() {}, err
	}
	return func() {
		_ = deadlineReader.SetReadDeadline(time.Time{})
	}, nil
}

// GCSLogEntryStandard represents the standard fields of a GCS log entry.
// These fields are common across all log entries and map directly to JSON fields.
type GCSLogEntryStandard struct {
	Time    time.Time    `json:"time"`
	Level   logrus.Level `json:"level"`
	Message string       `json:"msg"`
}

// GCSLogEntry represents a complete GCS log entry including standard fields
// and any additional custom fields that may be present in the log output.
type GCSLogEntry struct {
	GCSLogEntryStandard
	Fields map[string]interface{}
}

// UnmarshalJSON implements json.Unmarshaler for GCSLogEntry.
// It performs custom unmarshaling with the following behaviors:
//   - Sets default log level to Info if not specified
//   - Clamps log levels to Error or above (prevents Fatal/Panic propagation)
//   - Handles ETW (Event Tracing for Windows) log entries with alternate message field names
//   - Removes standard fields (time, level, msg) from the Fields map to avoid duplication
//   - Normalizes floating-point numbers that are whole numbers to int64
//
// This method is optimized to minimize allocations and redundant map operations.
func (e *GCSLogEntry) UnmarshalJSON(b []byte) error {
	// Default the log level to info.
	e.Level = logrus.InfoLevel

	// Identify ETW records before decoding their timestamps.
	if err := json.Unmarshal(b, &e.Fields); err != nil {
		return err
	}

	entry := struct {
		*GCSLogEntryStandard
		Time json.RawMessage `json:"time"`
	}{GCSLogEntryStandard: &e.GCSLogEntryStandard}
	if err := json.Unmarshal(b, &entry); err != nil {
		return err
	}
	if len(entry.Time) != 0 {
		if e.Fields["Source"] == "ETW" {
			var timestamp string
			if err := json.Unmarshal(entry.Time, &timestamp); err != nil {
				return err
			}
			// Log Forward Service can insert U+000E formatting markers when
			// rendering ETW FILETIME fields. Do not alter other event data.
			if strings.ContainsRune(timestamp, '\u000e') {
				normalized, err := json.Marshal(strings.ReplaceAll(timestamp, "\u000e", ""))
				if err != nil {
					return err
				}
				entry.Time = normalized
			}
		}
		if err := json.Unmarshal(entry.Time, &e.Time); err != nil {
			return err
		}
	}

	// Do not allow fatal or panic level errors to propagate.
	if e.Level < logrus.ErrorLevel {
		e.Level = logrus.ErrorLevel
	}

	// Delete standard fields to avoid duplication
	for _, f := range []string{"time", "level", "msg"} {
		delete(e.Fields, f)
	}

	// Handle ETW (Event Tracing for Windows) log entries that may have
	// alternate message field names ("message" or "Message" instead of "msg")
	if e.Fields["Source"] == "ETW" {
		// Check for alternate message fields and use the first one found
		for _, f := range []string{"message", "Message"} {
			if msg, ok := e.Fields[f].(string); ok {
				e.Message = msg
				delete(e.Fields, f)
				break
			}
		}
	}

	// Normalize floating-point values that represent whole numbers to int64.
	// This reduces type inconsistencies in log field values.
	for k, v := range e.Fields {
		if d, ok := v.(float64); ok && float64(int64(d)) == d {
			e.Fields[k] = int64(d)
		}
	}

	return nil
}
