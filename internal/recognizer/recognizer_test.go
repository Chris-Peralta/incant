package recognizer

import (
	"encoding/json"
	"strings"
	"testing"
)

// A bake-off records the config it ran with.
func TestAConfigWithALoggerIsRecorded(t *testing.T) {
	data, err := json.Marshal(Config{Mode: "offline", Log: t.Logf})
	if err != nil || !strings.Contains(string(data), `"Mode":"offline"`) {
		t.Errorf("recorded %s, %v", data, err)
	}
}
