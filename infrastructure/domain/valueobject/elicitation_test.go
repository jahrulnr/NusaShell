package valueobject

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestNewElicitation(t *testing.T) {
	for _, c := range []struct {
		mode, schema, url string
		ok                bool
	}{
		{"form", `{"type":"object","properties":{}}`, "", true},
		{"form", `{"properties":{}}`, "", true},
		{"form", `{"type":"array"}`, "", false},
		{"form", ``, "", false},
		{"url", ``, "https://example.com/login", true},
		{"url", ``, "javascript:alert(1)", false},
		{"url", ``, "/relative", false},
		{"other", ``, "", false},
	} {
		_, err := NewElicitation("eli_1", c.mode, "m", json.RawMessage(c.schema), c.url)
		if (err == nil) != c.ok {
			t.Errorf("%s %s %s: err = %v", c.mode, c.schema, c.url, err)
		}
	}
}

func TestElicitationCheck(t *testing.T) {
	schema := `{"type":"object","required":["env","n"],"properties":{
		"env":{"type":"string","enum":["dev","prod"]},
		"n":{"type":"integer","minimum":1,"maximum":5},
		"note":{"type":"string","maxLength":4,"pattern":"^[a-z]*$"},
		"on":{"type":"boolean"},
		"tags":{"type":"array","items":{"anyOf":[{"const":"a"},{"const":"b"}]},"maxItems":2}}}`
	e, err := NewElicitation("eli_1", "form", "", json.RawMessage(schema), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		content string
		ok      bool
	}{
		{`{"env":"dev","n":2}`, true},
		{`{"env":"dev","n":2,"note":"abc","on":true,"tags":["a","b"]}`, true},
		{`{"env":"dev"}`, false},                        // required n
		{`{"env":"qa","n":2}`, false},                   // not a choice
		{`{"env":"dev","n":2.5}`, false},                // not an integer
		{`{"env":"dev","n":9}`, false},                  // over maximum
		{`{"env":"dev","n":2,"note":"toolong"}`, false}, // over maxLength
		{`{"env":"dev","n":2,"note":"AB"}`, false},      // pattern
		{`{"env":"dev","n":2,"on":"yes"}`, false},       // not a boolean
		{`{"env":"dev","n":2,"tags":["c"]}`, false},     // not an item choice
		{`{"env":"dev","n":2,"extra":1}`, false},        // unknown field
		{`[1]`, false},
	} {
		if err := e.Check(json.RawMessage(c.content)); (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.content, err)
		}
	}
	u, _ := NewElicitation("eli_2", "url", "", nil, "https://example.com")
	if err := u.Check(nil); err != nil {
		t.Fatalf("a URL request takes no content: %v", err)
	}
}

func TestElicitationAnswerValid(t *testing.T) {
	for _, c := range []struct {
		a  ElicitationAnswer
		ok bool
	}{
		{ElicitationAnswer{Action: "accept", Content: json.RawMessage(`{}`)}, true},
		{ElicitationAnswer{Action: "decline"}, true},
		{ElicitationAnswer{Action: "cancel", Content: json.RawMessage(`{"x":1}`)}, false},
		{ElicitationAnswer{Action: ""}, false},
	} {
		if c.a.Valid() != c.ok {
			t.Errorf("%+v valid = %v", c.a, !c.ok)
		}
	}
}

func opt(t *testing.T, id, label string) ElicitationOption {
	t.Helper()
	o, err := NewElicitationOption(id, label, "")
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestNewQuestionElicitation(t *testing.T) {
	good := []ElicitationOption{opt(t, "a", "Alpha"), opt(t, "b", "Beta")}
	for _, c := range []struct {
		name       string
		message    string
		answerType enum.AnswerType
		options    []ElicitationOption
		ok         bool
	}{
		{"single", "Pick one", enum.AnswerTypeSingleSelect, good, true},
		{"multi", "Pick some", enum.AnswerTypeMultiSelect, good, true},
		{"free text", "Say it", enum.AnswerTypeFreeText, nil, true},
		{"empty question", "  ", enum.AnswerTypeSingleSelect, good, false},
		{"long question", strings.Repeat("q", 2001), enum.AnswerTypeSingleSelect, good, false},
		{"bad type", "Pick", enum.AnswerType("other"), good, false},
		{"one option", "Pick", enum.AnswerTypeSingleSelect, good[:1], false},
		{"too many", "Pick", enum.AnswerTypeMultiSelect, make([]ElicitationOption, 25), false},
		{"free text with options", "Say it", enum.AnswerTypeFreeText, good, false},
		{"dup id", "Pick", enum.AnswerTypeSingleSelect, []ElicitationOption{opt(t, "a", "Alpha"), opt(t, "a", "Beta")}, false},
		{"dup label", "Pick", enum.AnswerTypeSingleSelect, []ElicitationOption{opt(t, "a", "Same"), opt(t, "b", "Same")}, false},
	} {
		e, err := NewQuestionElicitation("eli_q", c.message, c.answerType, c.options, true, true)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if !c.ok {
			continue
		}
		if e.Mode() != "question" || e.AnswerType() != c.answerType || !e.AllowCustom() || !e.Blocking() {
			t.Errorf("%s: accessors = %q %q %v %v", c.name, e.Mode(), e.AnswerType(), e.AllowCustom(), e.Blocking())
		}
	}
	// Form and URL requests block and carry no question contract.
	f, _ := NewElicitation("eli_f", "form", "m", json.RawMessage(`{"type":"object"}`), "")
	if !f.Blocking() || f.AnswerType() != "" || len(f.Options()) != 0 {
		t.Fatalf("form question fields = %+v", f)
	}
}

// The constructor owns its option list: mutating the caller's slice
// afterwards cannot rewrite the question.
func TestNewQuestionElicitationOwnsOptions(t *testing.T) {
	opts := []ElicitationOption{opt(t, "a", "Alpha"), opt(t, "b", "Beta")}
	e, err := NewQuestionElicitation("eli_q", "Pick", enum.AnswerTypeSingleSelect, opts, true, true)
	if err != nil {
		t.Fatal(err)
	}
	opts[0] = opt(t, "zzz", "Changed")
	if got := e.Options()[0].ID(); got != "a" {
		t.Fatalf("option mutated through the caller's slice: %q", got)
	}
}

func TestQuestionAnswer(t *testing.T) {
	mk := func(t *testing.T, answerType enum.AnswerType, allowCustom bool) Elicitation {
		t.Helper()
		e, err := NewQuestionElicitation("eli_q", "Pick", answerType,
			[]ElicitationOption{opt(t, "a", "Alpha"), opt(t, "b", "Beta")}, allowCustom, true)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	free, err := NewQuestionElicitation("eli_f", "Say it", enum.AnswerTypeFreeText, nil, false, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		e    Elicitation
		in   string
		out  QuestionAnswer
		ok   bool
	}{
		{"single pick", mk(t, enum.AnswerTypeSingleSelect, true), `{"selected":["a"]}`, QuestionAnswer{Selected: []string{"a"}}, true},
		{"single custom", mk(t, enum.AnswerTypeSingleSelect, true), `{"custom":"just this"}`, QuestionAnswer{Custom: "just this"}, true},
		{"single both refused", mk(t, enum.AnswerTypeSingleSelect, true), `{"selected":["a"],"custom":"x"}`, QuestionAnswer{}, false},
		{"single two refused", mk(t, enum.AnswerTypeSingleSelect, true), `{"selected":["a","b"]}`, QuestionAnswer{}, false},
		{"single empty refused", mk(t, enum.AnswerTypeSingleSelect, true), `{}`, QuestionAnswer{}, false},
		{"single custom not allowed", mk(t, enum.AnswerTypeSingleSelect, false), `{"custom":"x"}`, QuestionAnswer{}, false},
		{"multi picks keep order", mk(t, enum.AnswerTypeMultiSelect, false), `{"selected":["b","a"]}`, QuestionAnswer{Selected: []string{"b", "a"}}, true},
		{"multi custom refused without allow", mk(t, enum.AnswerTypeMultiSelect, false), `{"selected":["a"],"custom":"x"}`, QuestionAnswer{}, false},
		{"multi custom with allow", mk(t, enum.AnswerTypeMultiSelect, true), `{"selected":["a"],"custom":"x"}`, QuestionAnswer{Selected: []string{"a"}, Custom: "x"}, true},
		{"multi custom alone refused", mk(t, enum.AnswerTypeMultiSelect, true), `{"custom":"x"}`, QuestionAnswer{}, false},
		{"free text", free, `{"custom":"  hello  "}`, QuestionAnswer{Custom: "hello"}, true},
		{"free text blank refused", free, `{"custom":"   "}`, QuestionAnswer{}, false},
		{"free text selected refused", free, `{"custom":"x","selected":["a"]}`, QuestionAnswer{}, false},
		{"unknown option", mk(t, enum.AnswerTypeSingleSelect, true), `{"selected":["zzz"]}`, QuestionAnswer{}, false},
		{"duplicate option", mk(t, enum.AnswerTypeMultiSelect, true), `{"selected":["a","a"]}`, QuestionAnswer{}, false},
		{"unknown field", mk(t, enum.AnswerTypeSingleSelect, true), `{"selected":["a"],"extra":1}`, QuestionAnswer{}, false},
		{"not an object", mk(t, enum.AnswerTypeSingleSelect, true), `["a"]`, QuestionAnswer{}, false},
		{"empty selection is absent", mk(t, enum.AnswerTypeSingleSelect, true), `{"selected":[],"custom":"x"}`, QuestionAnswer{Custom: "x"}, true},
	} {
		ans, err := c.e.QuestionAnswer(json.RawMessage(c.in))
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if !c.ok {
			continue
		}
		if len(ans.Selected) != len(c.out.Selected) || ans.Custom != c.out.Custom {
			t.Errorf("%s: answer = %+v, want %+v", c.name, ans, c.out)
			continue
		}
		for i := range ans.Selected {
			if ans.Selected[i] != c.out.Selected[i] {
				t.Errorf("%s: order = %v, want %v", c.name, ans.Selected, c.out.Selected)
			}
		}
		// The parsed answer passes the request's own check.
		if err := c.e.Check(json.RawMessage(c.in)); err != nil {
			t.Errorf("%s: Check refused a valid answer: %v", c.name, err)
		}
	}
	// A form elicitation has no question answer.
	f, _ := NewElicitation("eli_f", "form", "", json.RawMessage(`{"type":"object"}`), "")
	if _, err := f.QuestionAnswer(json.RawMessage(`{}`)); err == nil {
		t.Fatal("a form elicitation answered as a question")
	}
}

// A one-field form answered by picking is a choice; its answer takes the
// field's shape and passes the form's own check.
func TestElicitationChoice(t *testing.T) {
	for _, c := range []struct {
		name, schema string
		ok           bool
		max          int
		picks        []string
		content      string
	}{
		{"enum", `{"type":"object","properties":{"env":{"type":"string","enum":["staging","prod"]}}}`, true, 1, []string{"prod"}, `{"env":"prod"}`},
		{"oneOf", `{"type":"object","properties":{"env":{"type":"string","oneOf":[{"const":"a"},{"const":"b"}]}}}`, true, 1, []string{"b"}, `{"env":"b"}`},
		{"boolean", `{"type":"object","properties":{"go":{"type":"boolean"}}}`, true, 1, []string{"No"}, `{"go":false}`},
		{"array", `{"type":"object","properties":{"tags":{"type":"array","maxItems":2,"items":{"enum":["x","y","z"]}}}}`, true, 2, []string{"x", "z"}, `{"tags":["x","z"]}`},
		{"free text", `{"type":"object","properties":{"name":{"type":"string"}}}`, false, 0, nil, ""},
		{"one choice", `{"type":"object","properties":{"env":{"type":"string","enum":["only"]}}}`, false, 0, nil, ""},
		{"two fields", `{"type":"object","properties":{"a":{"type":"boolean"},"b":{"type":"boolean"}}}`, false, 0, nil, ""},
	} {
		e, err := NewElicitation("e", "form", "q", json.RawMessage(c.schema), "")
		if err != nil {
			t.Fatal(err)
		}
		choice, ok := e.Choice()
		if ok != c.ok {
			t.Fatalf("%s: choice = %v", c.name, ok)
		}
		if !ok {
			continue
		}
		if choice.Max != c.max {
			t.Fatalf("%s: max = %d", c.name, choice.Max)
		}
		ans, err := choice.Answer(c.picks)
		if err != nil || string(ans.Content) != c.content || ans.Action != "accept" {
			t.Fatalf("%s: answer = %+v, %v", c.name, ans, err)
		}
		if err := e.Check(ans.Content); err != nil {
			t.Fatalf("%s: the answer fails the form: %v", c.name, err)
		}
		if _, err := choice.Answer([]string{"nope"}); err == nil {
			t.Fatalf("%s: an unknown pick must be refused", c.name)
		}
	}
}
