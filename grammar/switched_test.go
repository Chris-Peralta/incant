package grammar

import "testing"

func TestNothingMatchesWithoutOneOfItsTags(t *testing.T) {
	m, err := NewContext(shipped(t), map[string]Grammar{
		"shared": {Schema: SchemaVersion, Rules: map[string][]Alternative{
			"tool": {{Text: "gadget", When: []string{"tool"}}, {Text: "sprocket", When: []string{"tool"}}}}},
		"user": {Schema: SchemaVersion, Uses: []string{"shared"}, Rules: map[string][]Alternative{
			"thing": {{Text: "gizmo", ID: "gizmo", When: []string{"extra"}}, {Text: "widget", ID: "widget"}},
			"extra": {{Text: "gizmo", When: []string{"extra"}}},
			"prose": {{Text: "<text>", When: []string{"prose"}}}},
			Templates: []Template{
				{ID: "clear", Text: "shell clear", When: []string{"shell", "clear"}},
				{ID: "home", Text: "shell home"},
				{ID: "need", Text: "polish <extra>"},
				{ID: "option", Text: "wash [<extra>]"},
				{ID: "choice", Text: "grab <thing>"},
				{ID: "again", Text: "stack <extra>+"},
				{ID: "used", Text: "rent <tool>"},
				{ID: "words", Text: "polish <word>"},
				{ID: "note", Text: "jot <prose>"},
			}},
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	all := m.Switched(map[string][]string{"user": {"extra", "clear", "prose", "no such tag"}, "shared": {"tool"}})
	// Another grammar's tag of the same name is another tag.
	none := m.Switched(map[string][]string{"user": {"tool"}, "shared": {"extra", "shell"}})
	for text, want := range map[string][2]string{ // the template with the tags on, and off
		"shell clear":     {"clear", ""},
		"shell home":      {"home", "home"},
		"polish gizmo":    {"need", "words"},
		"wash":            {"option", "option"},
		"wash gizmo":      {"option", ""},
		"grab widget":     {"choice", "choice"},
		"grab gizmo":      {"choice", ""},
		"stack gizmo":     {"again", ""},
		"rent gadget":     {"used", ""},
		"jot hello world": {"note", ""},
	} {
		for i, m := range []*Matcher{all, none} {
			got := ""
			if said, ok := m.Parse(text); ok {
				got = said[0].Command.ID
			}
			if got != want[i] {
				t.Errorf("%q with the tags off %v: %q, want %q", text, i == 1, got, want[i])
			}
		}
	}
	// An alternative keeps its number whichever others are off.
	said, _ := none.Parse("grab widget")
	if v, ok := said[0].Command.Values["thing"].(Rule); !ok || v.Alt != 1 || v.ID != "widget" {
		t.Errorf("grab widget: %+v", said[0].Command.Values)
	}
}
