package valueobject

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// StudioParams are a studio room's call-owned request fields — the ones a
// tool call would pass — kept apart from the model's capability-checked
// MediaOptions. Zero fields mean the model's default.
type StudioParams struct {
	aspectRatio, size, resolution string
	count, duration               int
	generateAudio                 *bool
}

// NewStudioParams validates one immutable set of studio request fields.
func NewStudioParams(aspectRatio, size, resolution string, count, duration int, generateAudio *bool) (StudioParams, error) {
	p := StudioParams{
		aspectRatio: strings.TrimSpace(aspectRatio),
		size:        strings.TrimSpace(size),
		resolution:  strings.TrimSpace(resolution),
		count:       count,
		duration:    duration,
	}
	for name, value := range map[string]string{"aspect ratio": p.aspectRatio, "size": p.size, "resolution": p.resolution} {
		if utf8.RuneCountInString(value) > 32 {
			return StudioParams{}, errors.New("studio " + name + " must be at most 32 characters")
		}
	}
	if count < 0 || count > 4 {
		return StudioParams{}, errors.New("studio image count must be between 0 and 4")
	}
	if duration < 0 || duration > 600 {
		return StudioParams{}, errors.New("studio video duration must be between 0 and 600 seconds")
	}
	if generateAudio != nil {
		v := *generateAudio
		p.generateAudio = &v
	}
	return p, nil
}

func (p StudioParams) AspectRatio() string { return p.aspectRatio }
func (p StudioParams) Size() string        { return p.size }
func (p StudioParams) Resolution() string  { return p.resolution }
func (p StudioParams) Count() int          { return p.count }
func (p StudioParams) Duration() int       { return p.duration }

// GenerateAudio returns a copy of the nullable audio choice.
func (p StudioParams) GenerateAudio() *bool {
	if p.generateAudio == nil {
		return nil
	}
	v := *p.generateAudio
	return &v
}

// IsZero reports that every field asks for the model's default.
func (p StudioParams) IsZero() bool {
	return p.aspectRatio == "" && p.size == "" && p.resolution == "" && p.count == 0 && p.duration == 0 && p.generateAudio == nil
}
