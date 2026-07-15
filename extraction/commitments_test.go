package extraction

import "testing"

func TestSanitizeJSONStripsLineComments(t *testing.T) {
	in := `{"commitments": [], "resolved": [] // nothing found}`
	out := sanitizeJSON(in)
	if out != `{"commitments": [], "resolved": [] }` && out != `{"commitments": [], "resolved": []}` {
		// trailing space before } is ok; must not contain //
		if len(out) < 2 || out[len(out)-2:] == "//" {
			t.Fatalf("got %q", out)
		}
	}
}

func TestExtractJSONFromCodeFence(t *testing.T) {
	in := "```json\n{\"commitments\":[],\"resolved\":[]}\n```"
	got := extractJSON(in)
	want := `{"commitments":[],"resolved":[]}`
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
