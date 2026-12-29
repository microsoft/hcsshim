//go:build windows

package vmutils

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"golang.org/x/sys/windows"
)

func TestGCSLogEntry_UnmarshalJSON(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		expectedLevel  logrus.Level
		expectedMsg    string
		expectedFields map[string]interface{}
		wantErr        bool
	}{
		{
			name:          "basic log entry",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test message"}`,
			expectedLevel: logrus.InfoLevel,
			expectedMsg:   "test message",
		},
		{
			name:          "debug level becomes info",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"debug","msg":"debug message"}`,
			expectedLevel: logrus.DebugLevel,
			expectedMsg:   "debug message",
		},
		{
			name:          "error level stays error",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"error","msg":"error message"}`,
			expectedLevel: logrus.ErrorLevel,
			expectedMsg:   "error message",
		},
		{
			name:          "fatal level clamped to error",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"fatal","msg":"fatal message"}`,
			expectedLevel: logrus.ErrorLevel,
			expectedMsg:   "fatal message",
		},
		{
			name:          "panic level clamped to error",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"panic","msg":"panic message"}`,
			expectedLevel: logrus.ErrorLevel,
			expectedMsg:   "panic message",
		},
		{
			name:          "missing level defaults to info",
			input:         `{"time":"2024-01-15T10:30:00Z","msg":"message without level"}`,
			expectedLevel: logrus.InfoLevel,
			expectedMsg:   "message without level",
		},
		{
			name:          "ETW source with message field",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"","Source":"ETW","message":"etw message"}`,
			expectedLevel: logrus.InfoLevel,
			expectedMsg:   "etw message",
		},
		{
			name:          "ETW source with Message field (capitalized)",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"","Source":"ETW","Message":"ETW capitalized message"}`,
			expectedLevel: logrus.InfoLevel,
			expectedMsg:   "ETW capitalized message",
		},
		{
			name:          "custom fields preserved",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test","customField":"customValue","numericField":42}`,
			expectedLevel: logrus.InfoLevel,
			expectedMsg:   "test",
			expectedFields: map[string]interface{}{
				"customField":  "customValue",
				"numericField": int64(42), // whole numbers normalized to int64
			},
		},
		{
			name:          "floating point whole number normalized to int64",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test","count":100.0}`,
			expectedLevel: logrus.InfoLevel,
			expectedMsg:   "test",
			expectedFields: map[string]interface{}{
				"count": int64(100),
			},
		},
		{
			name:          "floating point with decimal preserved",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test","ratio":3.14}`,
			expectedLevel: logrus.InfoLevel,
			expectedMsg:   "test",
			expectedFields: map[string]interface{}{
				"ratio": 3.14,
			},
		},
		{
			name:    "invalid json",
			input:   `{invalid json`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields := make(map[string]interface{})
			entry := GCSLogEntry{Fields: fields}

			err := json.Unmarshal([]byte(tt.input), &entry)

			if tt.wantErr {
				if err == nil {
					t.Error("expected error but got none")
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if entry.Level != tt.expectedLevel {
				t.Errorf("level = %v, want %v", entry.Level, tt.expectedLevel)
			}

			if entry.Message != tt.expectedMsg {
				t.Errorf("message = %q, want %q", entry.Message, tt.expectedMsg)
			}

			// Check that standard fields are removed from Fields map
			standardFields := []string{"time", "level", "msg", "message", "Message"}
			for _, f := range standardFields {
				if _, exists := entry.Fields[f]; exists {
					t.Errorf("standard field %q should be removed from Fields map", f)
				}
			}

			// Check expected custom fields
			for k, v := range tt.expectedFields {
				if entry.Fields[k] != v {
					t.Errorf("field %q = %v (%T), want %v (%T)", k, entry.Fields[k], entry.Fields[k], v, v)
				}
			}
		})
	}
}

func TestGCSLogEntry_UnmarshalJSON_Time(t *testing.T) {
	input := `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test"}`
	fields := make(map[string]interface{})
	entry := GCSLogEntry{Fields: fields}

	err := json.Unmarshal([]byte(input), &entry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expectedTime := time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC)
	if !entry.Time.Equal(expectedTime) {
		t.Errorf("time = %v, want %v", entry.Time, expectedTime)
	}
}

func TestGCSLogEntryStandard(t *testing.T) {
	input := `{"time":"2024-01-15T10:30:00Z","level":"warning","msg":"warning message"}`
	var entry GCSLogEntryStandard

	err := json.Unmarshal([]byte(input), &entry)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if entry.Level != logrus.WarnLevel {
		t.Errorf("level = %v, want %v", entry.Level, logrus.WarnLevel)
	}

	if entry.Message != "warning message" {
		t.Errorf("message = %q, want %q", entry.Message, "warning message")
	}
}

func TestGCSLogEntryForwardedETWTime(t *testing.T) {
	const timestamp = "2026-11-05T14:32:55.464727700Z"
	const marked = `"\u000e2026\u000e-\u000e11\u000e-\u000e05T14:32:55.464727700Z"`
	want, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"ETW marked time", `{"Source":"ETW","Time":` + marked + `}`, false},
		{"ETW uppercase escape", `{"Source":"ETW","Time":` + strings.ReplaceAll(marked, "000e", "000E") + `}`, false},
		{"ETW lowercase time", `{"Source":"ETW","time":` + marked + `}`, false},
		{"ETW valid time", `{"Source":"ETW","Time":"` + timestamp + `"}`, false},
		{"ordinary valid time", `{"time":"` + timestamp + `"}`, false},
		{"ordinary marked time", `{"time":` + marked + `}`, true},
		{"other source marked time", `{"Source":"other","Time":` + marked + `}`, true},
		{"ETW invalid time", `{"Source":"ETW","Time":"\u000enot-a-timestamp"}`, true},
		{"ETW other control character", `{"Source":"ETW","Time":"\u000f2026-11-05T14:32:55.464727700Z"}`, true},
		{"ETW numeric time", `{"Source":"ETW","Time":123}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var entry GCSLogEntry
			err := json.Unmarshal([]byte(tc.input), &entry)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected invalid timestamp to be rejected")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !entry.Time.Equal(want) {
				t.Fatalf("time = %v, want %v", entry.Time, want)
			}
		})
	}
}

func TestParseGCSLogrus(t *testing.T) {
	// Create a hook to capture log entries
	hook := &testLogHook{}
	originalOutput := logrus.StandardLogger().Out
	logrus.SetOutput(io.Discard)
	logrus.AddHook(hook)
	defer func() {
		logrus.SetOutput(originalOutput)
		// Remove the hook by creating a new logger
		logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks))
	}()

	tests := []struct {
		name          string
		vmID          string
		input         string
		expectedCount int
		validate      func(t *testing.T, entries []*logrus.Entry)
	}{
		{
			name: "ETW FILETIME markers do not terminate stream",
			vmID: "test-vm-etw",
			input: `{"Source":"ETW","ProviderName":"Microsoft.Virtualization.GCSSidecar","Time":"\u000e2026\u000e-\u000e11\u000e-\u000e05T14:32:55.464727700Z","Level":"Info","Message":"Span\u000e","spanID":"707ab0753972cb10"}` +
				`{"time":"2026-11-05T14:32:56Z","level":"info","msg":"following event"}`,
			expectedCount: 2,
			validate: func(t *testing.T, entries []*logrus.Entry) {
				t.Helper()
				first := entries[0]
				if first.Message != "Span\u000e" || first.Data["spanID"] != "707ab0753972cb10" ||
					first.Data["ProviderName"] != "Microsoft.Virtualization.GCSSidecar" || first.Data["uvm-id"] != "test-vm-etw" {
					t.Fatalf("event metadata changed: %+v", first)
				}
				want := time.Date(2026, 11, 5, 14, 32, 55, 464727700, time.UTC)
				if got, ok := first.Data["vm.time"].(time.Time); !ok || !got.Equal(want) {
					t.Fatalf("vm.time = %v, want %v", first.Data["vm.time"], want)
				}
				if entries[1].Message != "following event" {
					t.Fatalf("following event not decoded: %+v", entries[1])
				}
			},
		},
		{
			name:          "single log entry",
			vmID:          "test-vm-1",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test message"}` + "\n",
			expectedCount: 1,
			validate: func(t *testing.T, entries []*logrus.Entry) {
				t.Helper()
				if entries[0].Message != "test message" {
					t.Errorf("message = %q, want %q", entries[0].Message, "test message")
				}
				if entries[0].Data["uvm-id"] != "test-vm-1" {
					t.Errorf("uvm-id = %v, want %v", entries[0].Data["uvm-id"], "test-vm-1")
				}
			},
		},
		{
			name:          "multiple log entries",
			vmID:          "test-vm-2",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"first"}` + "\n" + `{"time":"2024-01-15T10:30:01Z","level":"warning","msg":"second"}` + "\n",
			expectedCount: 2,
			validate: func(t *testing.T, entries []*logrus.Entry) {
				t.Helper()
				if entries[0].Message != "first" {
					t.Errorf("first message = %q, want %q", entries[0].Message, "first")
				}
				if entries[1].Message != "second" {
					t.Errorf("second message = %q, want %q", entries[1].Message, "second")
				}
			},
		},
		{
			name:          "empty input",
			vmID:          "test-vm-3",
			input:         "",
			expectedCount: 0,
		},
		{
			name:          "entry with custom fields",
			vmID:          "test-vm-4",
			input:         `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test","customKey":"customValue"}` + "\n",
			expectedCount: 1,
			validate: func(t *testing.T, entries []*logrus.Entry) {
				t.Helper()
				if entries[0].Data["customKey"] != "customValue" {
					t.Errorf("customKey = %v, want %v", entries[0].Data["customKey"], "customValue")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook.Reset()

			reader := strings.NewReader(tt.input)
			handler := ParseGCSLogrus(tt.vmID)
			handler(reader)

			if len(hook.Entries) != tt.expectedCount {
				t.Errorf("captured %d entries, want %d", len(hook.Entries), tt.expectedCount)
			}

			if tt.validate != nil && len(hook.Entries) > 0 {
				tt.validate(t, hook.Entries)
			}
		})
	}
}

func TestParseGCSLogrus_DiscardsOversizedRecord(t *testing.T) {
	hook := captureGCSLogs(t)

	oversized := `{"level":"info","msg":"oversized","a":[` +
		strings.Repeat("1,", maxGCSLogRecordSize) +
		`0]}`
	input := `{"level":"info","msg":"before"}` +
		oversized +
		`{"level":"info","msg":"after"}` +
		"\n"

	ParseGCSLogrus("test-vm")(strings.NewReader(input))

	if len(hook.Entries) != 3 {
		t.Fatalf("captured %d entries, want 3: %+v", len(hook.Entries), hook.Entries)
	}
	if hook.Entries[0].Message != "before" {
		t.Fatalf("first message = %q, want before", hook.Entries[0].Message)
	}
	oversizedEntry := hook.Entries[1]
	if oversizedEntry.Message != "gcs log record too large; discarded" {
		t.Fatalf("discard warning = %q", oversizedEntry.Message)
	}
	if oversizedEntry.Data["uvm-id"] != "test-vm" {
		t.Fatalf("discard warning uvm-id = %v", oversizedEntry.Data["uvm-id"])
	}
	if oversizedEntry.Data["limit"] != maxGCSLogRecordSize {
		t.Fatalf("discard warning limit = %v, want %d", oversizedEntry.Data["limit"], maxGCSLogRecordSize)
	}
	discarded, ok := oversizedEntry.Data["discarded"].(int64)
	if !ok || discarded < maxGCSLogRecordSize/2 {
		t.Fatalf("discard warning discarded = %v, want at least %d bytes", oversizedEntry.Data["discarded"], maxGCSLogRecordSize/2)
	}
	if hook.Entries[2].Message != "after" {
		t.Fatalf("last message = %q, want after", hook.Entries[2].Message)
	}
}

func TestParseGCSLogrus_DiscardsOversizedWhitespace(t *testing.T) {
	hook := captureGCSLogs(t)
	input := strings.Repeat(" ", maxGCSLogRecordSize+1) +
		`{"level":"info","msg":"after whitespace"}`

	ParseGCSLogrus("test-vm")(strings.NewReader(input))

	if len(hook.Entries) != 2 {
		t.Fatalf("captured %d entries, want 2: %+v", len(hook.Entries), hook.Entries)
	}
	if hook.Entries[0].Message != "gcs log record too large; discarded" {
		t.Fatalf("discard warning = %q", hook.Entries[0].Message)
	}
	if hook.Entries[1].Message != "after whitespace" {
		t.Fatalf("last message = %q, want after whitespace", hook.Entries[1].Message)
	}
}

func TestParseGCSLogrus_PreservesPartialRecordOnDisconnect(t *testing.T) {
	hook := captureGCSLogs(t)
	partial := `{"level":"info","msg":"partial`
	reader := &dataThenErrorReader{
		data: []byte(partial),
		err:  windows.WSAECONNRESET,
	}

	ParseGCSLogrus("test-vm")(reader)

	if len(hook.Entries) != 1 {
		t.Fatalf("captured %d entries, want 1: %+v", len(hook.Entries), hook.Entries)
	}
	entry := hook.Entries[0]
	if entry.Message != "gcs terminated" {
		t.Fatalf("message = %q, want gcs terminated", entry.Message)
	}
	diagnostic, ok := entry.Data["stderr"].(string)
	if !ok || diagnostic != partial {
		t.Fatalf("stderr = %q, want %q", diagnostic, partial)
	}
	if entry.Data["truncated"] != true {
		t.Fatalf("truncated = %v, want true", entry.Data["truncated"])
	}
}

func TestParseGCSLogrus_AllowsRecordAtLimit(t *testing.T) {
	hook := captureGCSLogs(t)
	prefix := `{"level":"info","msg":"`
	suffix := `"}`
	message := strings.Repeat("a", maxGCSLogRecordSize-len(prefix)-len(suffix))
	record := prefix + message + suffix
	if len(record) != maxGCSLogRecordSize {
		t.Fatalf("record size = %d, want %d", len(record), maxGCSLogRecordSize)
	}

	ParseGCSLogrus("test-vm")(strings.NewReader(record))

	if len(hook.Entries) != 1 {
		t.Fatalf("captured %d entries, want 1", len(hook.Entries))
	}
	if hook.Entries[0].Message != message {
		t.Fatal("record at the size limit was not forwarded intact")
	}
}

func TestParseGCSLogrus_ClosesUnrecoverableOversizedRecord(t *testing.T) {
	hook := captureGCSLogs(t)
	input := `{"level":"info","msg":"unterminated` +
		strings.Repeat("a", maxGCSLogRecordSize+maxGCSLogDiscardSize+1)

	ParseGCSLogrus("test-vm")(strings.NewReader(input))

	if len(hook.Entries) != 1 {
		t.Fatalf("captured %d entries, want 1: %+v", len(hook.Entries), hook.Entries)
	}
	entry := hook.Entries[0]
	if entry.Message != "gcs terminated" {
		t.Fatalf("message = %q, want gcs terminated", entry.Message)
	}
	errorText, ok := entry.Data[logrus.ErrorKey].(string)
	if !ok || !strings.Contains(errorText, "exceeded discard limit") {
		t.Fatalf("error = %v", entry.Data[logrus.ErrorKey])
	}
}

func TestReadGCSLogObject_DeadlineBeforeReadAtLimit(t *testing.T) {
	reader := &deadlineTrackingReader{
		Reader: bytes.NewReader(bytes.Repeat([]byte("a"), maxGCSLogRecordSize-1)),
	}
	buffered := bufio.NewReader(reader)

	_, err := readGCSLogObject(buffered, reader, gcsLogJSONState{depth: 1}, '{')
	var oversized *gcsLogRecordTooLargeError
	if !errors.As(err, &oversized) {
		t.Fatalf("error = %v, want oversized record error", err)
	}
	if reader.deadlineSets != 1 {
		t.Fatalf("read deadline sets = %d, want 1", reader.deadlineSets)
	}
}

func TestParseGCSLogrus_BoundsMalformedRecordDiagnostic(t *testing.T) {
	hook := captureGCSLogs(t)
	input := `{"not-json":` + strings.Repeat("x", maxGCSLogTerminationOutput*2) + `}`

	ParseGCSLogrus("test-vm")(strings.NewReader(input))

	if len(hook.Entries) != 1 {
		t.Fatalf("captured %d entries, want 1: %+v", len(hook.Entries), hook.Entries)
	}
	entry := hook.Entries[0]
	if entry.Message != "gcs log read" {
		t.Fatalf("message = %q, want gcs log read", entry.Message)
	}
	diagnostic, ok := entry.Data["stderr"].(string)
	if !ok {
		t.Fatalf("stderr = %T, want string", entry.Data["stderr"])
	}
	if len(diagnostic) > maxGCSLogTerminationOutput {
		t.Fatalf("diagnostic length = %d, limit %d", len(diagnostic), maxGCSLogTerminationOutput)
	}
	if entry.Data["truncated"] != true {
		t.Fatalf("truncated = %v, want true", entry.Data["truncated"])
	}
}

func TestParseGCSLogrus_BoundsRenderedError(t *testing.T) {
	hook := captureGCSLogs(t)
	input := `{"level":"` + strings.Repeat("x", maxGCSLogTerminationOutput*3) + `","msg":"test"}`

	ParseGCSLogrus("test-vm")(strings.NewReader(input))

	if len(hook.Entries) != 1 {
		t.Fatalf("captured %d entries, want 1: %+v", len(hook.Entries), hook.Entries)
	}
	entry := hook.Entries[0]
	errorText, ok := entry.Data[logrus.ErrorKey].(string)
	if !ok {
		t.Fatalf("error = %T, want string", entry.Data[logrus.ErrorKey])
	}
	if len(errorText) > maxGCSLogTerminationOutput {
		t.Fatalf("error length = %d, limit %d", len(errorText), maxGCSLogTerminationOutput)
	}
	if entry.Data["truncated"] != true {
		t.Fatalf("truncated = %v, want true", entry.Data["truncated"])
	}
}

func TestParseGCSLogrus_BoundsTerminationDiagnostic(t *testing.T) {
	hook := captureGCSLogs(t)
	input := strings.Repeat("panic", maxGCSLogTerminationOutput)

	ParseGCSLogrus("test-vm")(strings.NewReader(input))

	if len(hook.Entries) != 1 {
		t.Fatalf("captured %d entries, want 1: %+v", len(hook.Entries), hook.Entries)
	}
	diagnostic, ok := hook.Entries[0].Data["stderr"].(string)
	if !ok {
		t.Fatalf("stderr = %T, want string", hook.Entries[0].Data["stderr"])
	}
	if len(diagnostic) > maxGCSLogTerminationOutput {
		t.Fatalf("diagnostic length = %d, limit %d", len(diagnostic), maxGCSLogTerminationOutput)
	}
	if hook.Entries[0].Data["truncated"] != true {
		t.Fatalf("truncated = %v, want true", hook.Entries[0].Data["truncated"])
	}
}

func TestReadGCSLogTerminationOutput_MarksReadErrorTruncated(t *testing.T) {
	reader := &dataThenErrorReader{
		data: []byte("partial panic output"),
		err:  errors.New("read deadline exceeded"),
	}

	data, truncated := readGCSLogTerminationOutput(bufio.NewReader(reader), reader, 0)

	if string(data) != "partial panic output" {
		t.Fatalf("data = %q, want partial panic output", data)
	}
	if !truncated {
		t.Fatal("read error was not reported as truncated")
	}
}

func captureGCSLogs(t *testing.T) *testLogHook {
	t.Helper()
	hook := &testLogHook{}
	originalOutput := logrus.StandardLogger().Out
	logrus.SetOutput(io.Discard)
	logrus.AddHook(hook)
	t.Cleanup(func() {
		logrus.SetOutput(originalOutput)
		logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks))
	})
	return hook
}

type deadlineTrackingReader struct {
	*bytes.Reader
	deadlineSets int
}

func (r *deadlineTrackingReader) SetReadDeadline(deadline time.Time) error {
	if !deadline.IsZero() {
		r.deadlineSets++
	}
	return nil
}

type dataThenErrorReader struct {
	data []byte
	err  error
	done bool
}

func (r *dataThenErrorReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	return copy(p, r.data), nil
}

func (r *dataThenErrorReader) SetReadDeadline(time.Time) error {
	return nil
}

func TestParseGCSLogrus_InvalidJSON(t *testing.T) {
	hook := &testLogHook{}
	originalOutput := logrus.StandardLogger().Out
	logrus.SetOutput(io.Discard)
	logrus.AddHook(hook)
	defer func() {
		logrus.SetOutput(originalOutput)
		logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks))
	}()

	// Test with invalid JSON followed by valid trailing content (simulating panic stack)
	input := `{"invalid json`
	reader := strings.NewReader(input)

	handler := ParseGCSLogrus("test-vm")
	handler(reader)

	// Should capture error log for read failure and/or termination message
	// The exact behavior depends on whether there's trailing content
	// At minimum, should not panic
}

func TestParseGCSLogrus_TrailingContent(t *testing.T) {
	hook := &testLogHook{}
	originalOutput := logrus.StandardLogger().Out
	logrus.SetOutput(io.Discard)
	logrus.AddHook(hook)
	defer func() {
		logrus.SetOutput(originalOutput)
		logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks))
	}()

	// Valid entry followed by panic stack trace
	input := `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"last message"}
panic: something went wrong
goroutine 1 [running]:
main.main()
	/app/main.go:10 +0x45`

	reader := strings.NewReader(input)
	handler := ParseGCSLogrus("test-vm")
	handler(reader)

	// Should have processed the valid entry and logged the panic stack
	found := false
	for _, entry := range hook.Entries {
		if entry.Message == "last message" {
			found = true
			break
		}
	}
	if !found {
		t.Error("expected to find 'last message' entry")
	}

	// Should also have logged the "gcs terminated" error with stderr content
	foundTerminated := false
	for _, entry := range hook.Entries {
		if entry.Message == "gcs terminated" {
			foundTerminated = true
			stderr, ok := entry.Data["stderr"].(string)
			if !ok {
				t.Error("stderr field not found or not a string")
			} else if !strings.Contains(stderr, "panic: something went wrong") {
				t.Errorf("stderr = %q, should contain panic message", stderr)
			}
			break
		}
	}
	if !foundTerminated {
		t.Error("expected to find 'gcs terminated' entry")
	}
}

func TestParseGCSLogrus_VMTimeField(t *testing.T) {
	hook := &testLogHook{}
	originalOutput := logrus.StandardLogger().Out
	logrus.SetOutput(io.Discard)
	logrus.AddHook(hook)
	defer func() {
		logrus.SetOutput(originalOutput)
		logrus.StandardLogger().ReplaceHooks(make(logrus.LevelHooks))
	}()

	input := `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"test"}` + "\n"
	reader := strings.NewReader(input)

	handler := ParseGCSLogrus("test-vm")
	handler(reader)

	if len(hook.Entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(hook.Entries))
	}

	vmTime, ok := hook.Entries[0].Data["vm.time"]
	if !ok {
		t.Error("vm.time field not found")
	}

	expectedTime := time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC)
	if vmTimeTyped, ok := vmTime.(time.Time); ok {
		if !vmTimeTyped.Equal(expectedTime) {
			t.Errorf("vm.time = %v, want %v", vmTimeTyped, expectedTime)
		}
	} else {
		t.Errorf("vm.time is not time.Time, got %T", vmTime)
	}
}

func TestOutputHandlerCreator_Interface(t *testing.T) {
	// Verify that ParseGCSLogrus satisfies the OutputHandlerCreator interface
	var creator OutputHandlerCreator = ParseGCSLogrus
	handler := creator("test-vm")
	if handler == nil {
		t.Error("ParseGCSLogrus should return a non-nil handler")
	}
}

// testLogHook is a logrus hook that captures log entries for testing
type testLogHook struct {
	Entries []*logrus.Entry
}

func (h *testLogHook) Levels() []logrus.Level {
	return logrus.AllLevels
}

func (h *testLogHook) Fire(entry *logrus.Entry) error {
	h.Entries = append(h.Entries, entry)
	return nil
}

func (h *testLogHook) Reset() {
	h.Entries = nil
}

// BenchmarkGCSLogEntry_UnmarshalJSON benchmarks JSON unmarshaling performance
func BenchmarkGCSLogEntry_UnmarshalJSON(b *testing.B) {
	input := []byte(`{"time":"2024-01-15T10:30:00Z","level":"info","msg":"benchmark test message","field1":"value1","field2":42,"field3":3.14}`)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fields := make(map[string]interface{})
		entry := GCSLogEntry{Fields: fields}
		_ = json.Unmarshal(input, &entry)
	}
}

// BenchmarkParseGCSLogrus benchmarks the log parsing handler
func BenchmarkParseGCSLogrus(b *testing.B) {
	logrus.SetOutput(io.Discard)

	input := `{"time":"2024-01-15T10:30:00Z","level":"info","msg":"benchmark message","field":"value"}
{"time":"2024-01-15T10:30:01Z","level":"warning","msg":"second message","count":42}
{"time":"2024-01-15T10:30:02Z","level":"error","msg":"third message","error":"something failed"}
`
	inputBytes := []byte(input)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reader := bytes.NewReader(inputBytes)
		handler := ParseGCSLogrus("bench-vm")
		handler(reader)
	}
}
