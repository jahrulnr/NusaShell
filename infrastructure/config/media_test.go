package config

import "testing"

func TestMediaTTSOfflineVoiceNormalize(t *testing.T) {
	var c MediaConfig
	c.TTSOfflineVoice = "  id_ID-news_tts-medium  "
	c.Normalize()
	if c.TTSOfflineVoice != "id_ID-news_tts-medium" {
		t.Fatalf("TTSOfflineVoice = %q, want trimmed", c.TTSOfflineVoice)
	}

	var empty MediaConfig
	empty.Normalize()
	if empty.TTSOfflineVoice != "" {
		t.Fatalf("default TTSOfflineVoice = %q, want empty", empty.TTSOfflineVoice)
	}
}
