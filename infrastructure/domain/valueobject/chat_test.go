package valueobject

import "testing"

func TestParseChatMediaKind(t *testing.T) {
	for _, k := range []ChatMediaKind{"", ChatMediaImage, ChatMediaVideo, ChatMediaAudio, ChatMediaDocument} {
		got, err := ParseChatMediaKind(string(k))
		if err != nil || got != k {
			t.Fatalf("ParseChatMediaKind(%q) = %q, %v; want %q, nil", k, got, err, k)
		}
	}
	if _, err := ParseChatMediaKind("gif"); err == nil || err.Error() != "kind must be one of image, video, audio, document" {
		t.Fatalf("gif err = %v", err)
	}
}
