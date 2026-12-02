package retain

import (
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	in := "Here:\n```go\nfunc main(){}\n```\nand ```sh\nls\n``` done " + strings.Repeat("a", 100)
	out := Clean(in, 60)
	if strings.Contains(out, "func main") || !strings.Contains(out, "[code omitted]") {
		t.Errorf("fence not stripped: %s", out)
	}
	if len(out) > 64 {
		t.Errorf("not clipped: %d", len(out))
	}
}

func TestSkip(t *testing.T) {
	if !Skip(Turn{Intent: "transient", Answer: "ok"}) {
		t.Error("short transient should skip")
	}
	if Skip(Turn{Intent: "transient", Answer: strings.Repeat("x", 500)}) {
		t.Error("long transient answer should be kept")
	}
	if Skip(Turn{Intent: "recall", Answer: "short"}) {
		t.Error("recall turn should be kept")
	}
	if !Skip(Turn{Intent: "recall", Answer: " "}) {
		t.Error("empty answer should skip")
	}
}

func TestUUID(t *testing.T) {
	a, b := uuidFrom("s", "1:abcd"), uuidFrom("s", "1:abcd")
	if a != b || len(a) != 36 || a[14] != '4' {
		t.Errorf("uuid: %s %s", a, b)
	}
	if uuidFrom("s", "2:abcd") == a {
		t.Error("uuid not distinct per turn")
	}
	// Two subagents of one session both start at index 0; the prompt hash
	// in the key keeps their turns apart.
	if uuidFrom("s", "1:ef01") == a {
		t.Error("uuid not distinct per prompt")
	}
}
