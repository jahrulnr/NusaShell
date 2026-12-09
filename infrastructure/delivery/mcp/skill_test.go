package deliverymcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

type skillRuntimeFake struct {
	conv string
	err  error
}

func (f *skillRuntimeFake) Catalog(_ context.Context, conv string) (repository.SkillCatalog, error) {
	f.conv = conv
	if f.err != nil {
		return repository.SkillCatalog{}, f.err
	}
	return repository.SkillCatalog{Skills: []repository.Skill{{Name: "demo", Description: "Demo", Path: "/w/.agents/skills/demo/SKILL.md", Source: "workspace", Digest: "abc"}}, Diagnostics: []string{"one malformed"}}, nil
}

func (f *skillRuntimeFake) Read(_ context.Context, conv, name string) (appskill.RuntimeRead, error) {
	f.conv = conv
	if f.err != nil {
		return appskill.RuntimeRead{}, f.err
	}
	return appskill.RuntimeRead{Name: name, Path: "/w/x/SKILL.md", Directory: "/w/x", Source: "workspace", Digest: "abc", File: "---\nexact\n"}, nil
}

func (f *skillRuntimeFake) ReadResource(_ context.Context, conv, name, path string) (string, error) {
	f.conv = conv
	if f.err != nil {
		return "", f.err
	}
	return "resource:" + name + ":" + path, nil
}

func TestSkillCatalogIsScopedAndReadOnly(t *testing.T) {
	rt := &skillRuntimeFake{}
	cat := Skill(rt)
	if cat.Name != "skill" || len(cat.Tools) != 3 {
		t.Fatalf("catalog = %+v", cat)
	}
	for _, forbidden := range []string{"save", "accept", "dismiss", "move", "delete", "write"} {
		if cat.Has(forbidden) {
			t.Fatalf("mutation tool %q exposed", forbidden)
		}
	}

	res, err := cat.Call(t.Context(), "conv-1", "list", nil)
	if err != nil {
		t.Fatal(err)
	}
	var catalog repository.SkillCatalog
	if err := json.Unmarshal([]byte(res.Text()), &catalog); err != nil {
		t.Fatalf("list is not canonical catalog JSON: %v", err)
	}
	if len(catalog.Skills) != 1 || catalog.Skills[0].Name != "demo" || catalog.Diagnostics[0] != "one malformed" || rt.conv != "conv-1" {
		t.Fatalf("list = %s scoped to %q", res.Text(), rt.conv)
	}

	res, err = cat.Call(t.Context(), "conv-1", "read", json.RawMessage(`{"name":"demo"}`))
	if err != nil {
		t.Fatal(err)
	}
	var read map[string]string
	if err := json.Unmarshal([]byte(res.Text()), &read); err != nil {
		t.Fatal(err)
	}
	if read["file"] != "---\nexact\n" || read["directory"] != "/w/x" || read["digest"] != "abc" {
		t.Fatalf("read = %s", res.Text())
	}

	res, err = cat.Call(t.Context(), "conv-1", "read_resource", json.RawMessage(`{"name":"demo","path":"refs/a.txt"}`))
	if err != nil || res.Text() != "resource:demo:refs/a.txt" {
		t.Fatalf("resource = %q %v", res.Text(), err)
	}
}

func TestSkillCatalogPropagatesUseCaseErrorsAndRejectsUnknownTools(t *testing.T) {
	cat := Skill(&skillRuntimeFake{err: errors.New("workspace unavailable")})
	if _, err := cat.Call(t.Context(), "conv-1", "list", nil); err == nil || !strings.Contains(err.Error(), "workspace unavailable") {
		t.Fatalf("list error = %v", err)
	}
	if _, err := cat.Call(t.Context(), "conv-1", "unknown", nil); err == nil || !strings.Contains(err.Error(), "unknown tool") {
		t.Fatalf("unknown tool = %v", err)
	}
}
