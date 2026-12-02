package valueobject

import "testing"

func TestStudioParamsValidation(t *testing.T) {
	audio := true
	p, err := NewStudioParams(" 16:9 ", "1024x1024", "2K", 4, 600, &audio)
	if err != nil {
		t.Fatal(err)
	}
	if p.AspectRatio() != "16:9" || p.Size() != "1024x1024" || p.Resolution() != "2K" || p.Count() != 4 || p.Duration() != 600 {
		t.Fatalf("params = %+v", p)
	}
	if got := p.GenerateAudio(); got == nil || !*got {
		t.Fatalf("generate audio = %v", got)
	}
	*p.GenerateAudio() = false
	if !*p.GenerateAudio() {
		t.Fatal("the nullable audio choice must be immutable outside the value")
	}
	var zero StudioParams
	if !zero.IsZero() {
		t.Fatal("zero params are not zero")
	}
	if _, err := NewStudioParams("", "", "", 5, 0, nil); err == nil {
		t.Fatal("count 5 was accepted")
	}
	if _, err := NewStudioParams("", "", "", 0, 601, nil); err == nil {
		t.Fatal("duration 601 was accepted")
	}
	long := "123456789012345678901234567890123"
	if _, err := NewStudioParams(long, "", "", 0, 0, nil); err == nil {
		t.Fatal("a long aspect ratio was accepted")
	}
}
