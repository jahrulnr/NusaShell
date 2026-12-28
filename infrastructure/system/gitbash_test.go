package system

import "testing"

func TestGitBashRoots(t *testing.T) {
	noEnv := func(string) string { return "" }
	cases := []struct {
		name     string
		recorded []string
		gitExe   string
		env      map[string]string
		want     []string
	}{
		{
			name:     "recorded path first",
			recorded: []string{`D:\Tools\Git`},
			gitExe:   `C:\Program Files\Git\cmd\git.exe`,
			want: []string{
				`D:\Tools\Git`,
				`C:\Program Files\Git`,
				`C:\Program Files`,
			},
		},
		{
			name:   "git.exe under cmd",
			gitExe: `C:\Program Files\Git\cmd\git.exe`,
			want: []string{
				`C:\Program Files\Git`,
				`C:\Program Files`,
			},
		},
		{
			name:   "git.exe under mingw64 bin",
			gitExe: `C:\Program Files\Git\mingw64\bin\git.exe`,
			want: []string{
				`C:\Program Files\Git\mingw64`,
				`C:\Program Files\Git`,
			},
		},
		{
			name: "duplicates differing in case appear once",
			recorded: []string{
				`C:\Program Files\Git`,
				`c:\program files\git\`,
				`C:\PROGRA~1\GIT`,
			},
			want: []string{`C:\Program Files\Git`, `C:\PROGRA~1\GIT`},
		},
		{
			name: "usual folders from env",
			env: map[string]string{
				"ProgramFiles":      `C:\Program Files`,
				"ProgramFiles(x86)": `C:\Program Files (x86)`,
				"LocalAppData":      `C:\Users\me\AppData\Local`,
				"USERPROFILE":       `C:\Users\me`,
			},
			want: []string{
				`C:\Program Files\Git`,
				`C:\Program Files (x86)\Git`,
				`C:\Users\me\AppData\Local\Programs\Git`,
				`C:\Users\me\scoop\apps\git\current`,
			},
		},
		{
			name: "all inputs empty",
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := noEnv
			if tc.env != nil {
				getenv = func(k string) string { return tc.env[k] }
			}
			got := gitBashRoots(tc.recorded, tc.gitExe, getenv)
			if len(got) != len(tc.want) {
				t.Fatalf("gitBashRoots = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("gitBashRoots = %v, want %v", got, tc.want)
				}
			}
		})
	}
}
