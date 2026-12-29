package service

import (
	"slices"
	"testing"
)

func TestTicketRelevantSkills(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "section with two bullets keeps order",
			body: "## Summary\nDoes a thing.\n\n## Relevant skills\n- `coding-workflow`: run the workflow\n- `board`: read the ticket\n",
			want: []string{"coding-workflow", "board"},
		},
		{
			name: "linked name",
			body: "## Relevant skills\n- [`coding-workflow`](/home/me/builtin-skills/coding-workflow/SKILL.md): run the workflow\n- [`local`](</home/me/my skills/local/SKILL.md>): house rules\n",
			want: []string{"coding-workflow", "local"},
		},
		{
			name: "no section",
			body: "## Summary\nDoes a thing.\n- `coding-workflow`\n",
			want: nil,
		},
		{
			name: "bullet without backticks ignored",
			body: "## Relevant skills\n- coding-workflow: plain text\n- `board`\n",
			want: []string{"board"},
		},
		{
			name: "uppercase and spaced names ignored",
			body: "## Relevant skills\n- `Coding-Workflow`\n- `has space`\n- `kebab-case-1`\n",
			want: []string{"kebab-case-1"},
		},
		{
			name: "section ends at next h2",
			body: "## Relevant skills\n- `board`\n\n## Notes\n- `other-skill`\n",
			want: []string{"board"},
		},
		{
			name: "duplicate names once",
			body: "## Relevant skills\n- `board`\n- `board`: again\n- `coding-workflow`\n",
			want: []string{"board", "coding-workflow"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TicketRelevantSkills(tc.body); !slices.Equal(got, tc.want) {
				t.Fatalf("TicketRelevantSkills = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTicketSkills(t *testing.T) {
	all := func(string) bool { return true }
	none := func(string) bool { return false }
	noCodingWorkflow := func(name string) bool { return name != "coding-workflow" }
	noBoard := func(name string) bool { return name != "board" }
	cases := []struct {
		name      string
		relevant  []string
		available func(string) bool
		want      []string
	}{
		{"relevant with coding-workflow, all available", []string{"coding-workflow"}, all, []string{"board", "coding-workflow"}},
		{"relevant without coding-workflow in catalog", []string{"coding-workflow"}, noCodingWorkflow, []string{"board"}},
		{"no relevant skills", nil, all, []string{"board"}},
		{"board unavailable still returns relevant", []string{"coding-workflow"}, noBoard, []string{"coding-workflow"}},
		{"nothing available", []string{"coding-workflow"}, none, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TicketSkills(tc.relevant, tc.available); !slices.Equal(got, tc.want) {
				t.Fatalf("TicketSkills = %v, want %v", got, tc.want)
			}
		})
	}
}
