package models

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

var laterShard = regexp.MustCompile(`(?i)-(\d{5})-of-\d{5}\.gguf$`)

// LocalFile looks at a model file the owner names.
func LocalFile(path string) (dservice.LlamaModelFile, error) {
	var none dservice.LlamaModelFile
	if rest, ok := strings.CutPrefix(path, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, rest)
		}
	}
	if !filepath.IsAbs(path) {
		return none, apperror.New(400, "Enter the whole path, starting at the disk or at your home folder.", nil)
	}
	path = filepath.Clean(path)
	st, err := os.Stat(path)
	switch {
	case err != nil:
		return none, apperror.New(404, "There is no file at "+path+".", err)
	case st.IsDir():
		return none, apperror.New(400, "This is a folder. Enter the path of the GGUF file in it.", nil)
	case !strings.EqualFold(filepath.Ext(path), ".gguf"):
		return none, apperror.New(400, "llama.cpp reads GGUF files. This one is not.", nil)
	case !PathFits(path):
		return none, apperror.New(400, "llama.cpp cannot open a path with # or ; in it. Rename the folder or the file.", nil)
	}
	if m := laterShard.FindStringSubmatch(path); m != nil && m[1] != "00001" {
		return none, apperror.New(400, "This is a later part of a split model. Choose its first part.", nil)
	}
	return dservice.LlamaModelFile{Name: filepath.Base(path), Path: path, Size: st.Size()}, nil
}
