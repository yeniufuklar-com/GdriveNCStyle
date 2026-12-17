package ncommander

import (
	"strings"
	"testing"
)

func exact(names ...string) func(string) bool {
	m := make(map[string]struct{}, len(names))
	for _, n := range names {
		m[n] = struct{}{}
	}
	return func(candidate string) bool {
		_, ok := m[candidate]
		return ok
	}
}

func ci(names ...string) func(string) bool {
	m := make(map[string]struct{}, len(names))
	for _, n := range names {
		m[n] = struct{}{}
	}
	return func(candidate string) bool {
		for k := range m {
			if strings.EqualFold(k, candidate) {
				return true
			}
		}
		return false
	}
}

func TestFlattenName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		taken func(string) bool
		want  string
	}{
		{
			name:  "available_unchanged",
			input: "a.jpg",
			taken: exact(),
			want:  "a.jpg",
		},
		{
			name:  "single_collision",
			input: "a.jpg",
			taken: exact("a.jpg"),
			want:  "a (2).jpg",
		},
		{
			name:  "multiple_collisions",
			input: "a.jpg",
			taken: exact("a.jpg", "a (2).jpg"),
			want:  "a (3).jpg",
		},
		{
			name:  "double_ext_tar_gz",
			input: "arsiv.tar.gz",
			taken: exact("arsiv.tar.gz"),
			want:  "arsiv (2).tar.gz",
		},
		{
			name:  "double_ext_preserves_case",
			input: "A.TAR.GZ",
			taken: exact("A.TAR.GZ"),
			want:  "A (2).TAR.GZ",
		},
		{
			name:  "dotfile_no_ext",
			input: ".gitignore",
			taken: exact(".gitignore"),
			want:  ".gitignore (2)",
		},
		{
			name:  "no_dot",
			input: "README",
			taken: exact("README"),
			want:  "README (2)",
		},
		{
			name:  "multiple_dots_splits_at_last",
			input: "a.b.c",
			taken: exact("a.b.c"),
			want:  "a.b (2).c",
		},
		{
			name:  "trailing_dot",
			input: "a.",
			taken: exact("a."),
			want:  "a. (2)",
		},
		{
			name:  "exact_double_ext_only",
			input: ".tar.gz",
			taken: exact(".tar.gz"),
			want:  ".tar.gz (2)",
		},
		{
			name:  "case_insensitive_collision",
			input: "A.JPG",
			taken: ci("a.jpg"),
			want:  "A (2).JPG",
		},
		{
			name:  "case_insensitive_multiple_collisions",
			input: "A.JPG",
			taken: ci("a.jpg", "a (2).JPG"),
			want:  "A (3).JPG",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := flattenName(tc.input, tc.taken)
			if got != tc.want {
				t.Fatalf("flattenName(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
