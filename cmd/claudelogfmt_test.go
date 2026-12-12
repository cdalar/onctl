package cmd

import (
	"bytes"
	"strings"
	"testing"
)

func TestLogFormatter(t *testing.T) {
	// Shapes from a real `claude -p --output-format stream-json --verbose`
	// run: two tool calls together, their results after both.
	in := `{"status":"running"}
{"type":"system","subtype":"init","model":"m1","session_id":"s"}
{"type":"system","subtype":"hook_started","session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"a.txt"}}]},"session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"cat nope"}}]},"session_id":"s"}
{"type":"rate_limit_event","rate_limit_info":{"status":"allowed"},"session_id":"s"}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"Exit code 1","is_error":true}]},"session_id":"s"}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"a\nb"}]},"session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"text","text":"All done."}]},"session_id":"s"}
{"type":"result","subtype":"success","result":"All done.","num_turns":2,"duration_ms":3000,"total_cost_usd":0.5,"session_id":"s"}
`
	var out bytes.Buffer
	f := &logFormatter{w: &out}
	for _, c := range []string{in[:30], in[30:]} { // split mid-line
		if _, err := f.Write([]byte(c)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Flush(); err != nil {
		t.Fatal(err)
	}
	want := `{"status":"running"}
── session started (m1)
▶ Read a.txt
▶ Bash cat nope
  ✘ Bash: Exit code 1
  ✔ Read: a b
All done.
── ✔ success after 2 turns, 3s, $0.50
`
	if got := out.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if strings.Count(out.String(), "All done.") != 1 {
		t.Error("the final text is repeated")
	}
}

func TestLogFormatterColor(t *testing.T) {
	in := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"a.txt"}}]},"session_id":"s"}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"x","is_error":true}]},"session_id":"s"}
`
	var out bytes.Buffer
	f := &logFormatter{w: &out, color: true}
	_, _ = f.Write([]byte(in))
	got := out.String()
	for _, w := range []string{"\033[36m▶\033[0m", "\033[1mRead\033[0m", "\033[31m✘\033[0m"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}
}

// A run's log repeats what the run read: an issue anyone can write, a
// file, a command's output. None of it may reach the terminal as an
// escape sequence, in a JSON line (where \u001b decodes to ESC) or a
// plain one.
func TestLogFormatterDropsControlCharacters(t *testing.T) {
	in := `{"type":"system","subtype":"init","model":"m\u001b[2J","session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Ba\u001b]0;x\u0007sh","input":{"command":"ls \u001b[31m"}}]},"session_id":"s"}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"out\u001b[2J"}]},"session_id":"s"}
{"type":"assistant","message":{"content":[{"type":"text","text":"line one\nline\u009b two\u001b[1A"}]},"session_id":"s"}
{"type":"result","subtype":"success","result":"bye\u001b[0m","num_turns":1,"duration_ms":1000,"total_cost_usd":0,"session_id":"s"}
` + "plain \x1b[2J line\n"
	var out bytes.Buffer
	f := &logFormatter{w: &out}
	if _, err := f.Write([]byte(in)); err != nil {
		t.Fatal(err)
	}
	if err := f.Flush(); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07\u009b") {
		t.Errorf("control characters got through:\n%q", got)
	}
	if !strings.Contains(got, "line one\nline two[1A\n") {
		t.Errorf("a text block keeps its lines:\n%q", got)
	}
}

// Shapes from a real `opencode run --format json` run (2.5.1), and the
// error it ends with when the model can't be used.
func TestLogFormatterOpenCode(t *testing.T) {
	in := `{"type":"step_start","timestamp":1,"sessionID":"ses_1","part":{"id":"p1","type":"step-start"}}
{"type":"tool_use","timestamp":2,"sessionID":"ses_1","part":{"type":"tool","tool":"write","state":{"status":"completed","input":{"content":"x","path":"hello.sh"},"output":"Created file successfully: hello.sh"}}}
{"type":"tool_use","timestamp":3,"sessionID":"ses_1","part":{"type":"tool","tool":"read","state":{"status":"error","input":{"path":"nope"},"error":{"type":"x","message":"not found"}}}}
{"type":"tool_use","timestamp":3,"sessionID":"ses_1","part":{"type":"tool","tool":"shell","state":{"status":"completed","input":{"command":"git commit"},"output":"who are you","metadata":{"metadata":{"status":"completed","exit":128}}}}}
{"type":"step_finish","timestamp":4,"sessionID":"ses_1","part":{"type":"step-finish","cost":0}}
{"type":"text","timestamp":5,"sessionID":"ses_1","part":{"type":"text","text":"Done.\u001b[2J"}}
{"type":"error","timestamp":6,"sessionID":"ses_1","error":{"type":"provider.auth","message":"port 8081 not allowed"}}
`
	var out bytes.Buffer
	f := &logFormatter{w: &out}
	if _, err := f.Write([]byte(in)); err != nil {
		t.Fatal(err)
	}
	want := `▶ write hello.sh
  ✔ write: Created file successfully: hello.sh
▶ read nope
  ✘ read: not found
▶ shell git commit
  ✘ shell: who are you
Done.[2J
── ✘ provider.auth: port 8081 not allowed
`
	if got := out.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
