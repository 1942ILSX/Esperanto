package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/1942ILSX/Esperanto/core"
)

func TestReadReference(t *testing.T) {
	env := newCLIEnv(t)
	env.env["ESPERANTO_PROJECT"] = "atlas"
	p := env.mustRunJSON("post", "Original", "--json")
	i := env.mustRunJSON("ask", p.Post.ID, "Question", "--json")
	for _, target := range []string{p.Post.ID, i.Item.ID} {
		ref := core.Reference{Project: p.Project, Target: target}
		raw, err := json.Marshal(ref)
		if err != nil {
			t.Fatal(err)
		}
		result := env.mustRunJSONStdin(string(raw)+"\n", "show", "-", "--compact", "--json")
		if result.Project != p.Project || result.Post == nil || result.Post.Body != "Original" ||
			(target == i.Item.ID && (result.Item == nil || result.Item.Body != "Question")) {
			t.Fatalf("reference selected the wrong record: %+v", result)
		}
	}

	other := newCLIEnv(t)
	other.mustRunText("-p", "atlas", "post", "Other team's P0001")
	raw, err := json.Marshal(core.Reference{Project: p.Project, Target: p.Post.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"atlas", "another"} {
		r := other.runWithStdin(string(raw), "-p", name, "show", "-", "--json")
		if r.code != 4 || decodeJSONError(t, r).Code != core.ErrConflict || r.stdout != "" {
			t.Errorf("different project %q: %+v", name, r)
		}
	}
}

func TestReferenceCannotChooseAnOperationOrHost(t *testing.T) {
	env := newCLIEnv(t)
	for _, text := range []string{
		"",
		`{"project":{"id":"","name":"atlas"},"target":"P0001"}`,
		`{"project":{"id":"x","name":"atlas"},"target":"https://example.org"}`,
		`{"project":{"id":"x","name":"atlas","url":"https://example.org"},"target":"P0001"}`,
		`{"project":{"id":"x","name":"atlas"},"target":"P0001","op":"post"}`,
		`{"project":{"id":"x","name":"atlas"},"target":"P0001"}{}`,
		`{"project":{"id":"x","name":"atlas"},"target":"P0001"}` + "\xff",
	} {
		r := env.runWithStdin(text, "-p", "atlas", "show", "-", "--json")
		if r.code != 2 || decodeJSONError(t, r).Code != core.ErrInvalid || r.stdout != "" {
			t.Errorf("invalid reference accepted: %+v", r)
		}
	}
	r := env.runWithStdin(strings.Repeat(" ", maxStdinBytes+1), "-p", "atlas", "show", "-", "--json")
	if r.code == 0 || decodeJSONError(t, r).Code != core.ErrTooLarge {
		t.Fatalf("oversize reference: %+v", r)
	}
	env.assertHomeUntouched()
}
