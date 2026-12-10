package grammar

import "testing"

func TestASwitchedOffTemplateParsesNothing(t *testing.T) {
	b := shipped(t)
	m, err := NewContext(b, map[string]Grammar{
		"user": {Schema: SchemaVersion, Templates: []Template{
			{ID: "deploy", Text: "deploy to staging"},
			{ID: "deploy-any", Text: "deploy to <word>"},
			{ID: "clear", Text: "shell clear"},
		}},
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	off := m.Switched(map[string][]string{"user": {"deploy", "clear"}})
	if _, ok := off.Parse("shell clear"); ok {
		t.Error("a switched-off template parsed")
	}
	if said, ok := off.Parse("deploy to staging"); !ok || said[0].Command.ID != "deploy-any" {
		t.Errorf("deploy to staging: %+v, want the template switched on", said)
	}
	if said, ok := m.Parse("shell clear"); !ok || said[0].Command.ID != "clear" {
		t.Errorf("switching changed the matcher switched from: %+v", said)
	}
	if on := m.Switched(map[string][]string{"user": {"no such id"}}); on != m {
		t.Error("switching nothing off made a matcher")
	}
}
