package relayserver

import "testing"

func TestParseRCEntry_AvoidsDoubleRootPrefix(t *testing.T) {
	root := "Windows/NETSISERP/9_0_72_0"

	cases := []struct {
		name     string
		itemPath string
		want     string
	}{
		{
			name:     "already prefixed by rclone operations/list",
			itemPath: "Windows/NETSISERP/9_0_72_0/NetTLB/CommonQuery50.tlb",
			want:     "Windows/NETSISERP/9_0_72_0/NetTLB/CommonQuery50.tlb",
		},
		{
			name:     "already prefixed with leading slash",
			itemPath: "/Windows/NETSISERP/9_0_72_0/NetTLB/CommonQuery50.tlb",
			want:     "Windows/NETSISERP/9_0_72_0/NetTLB/CommonQuery50.tlb",
		},
		{
			name:     "relative to root",
			itemPath: "NetTLB/CommonQuery50.tlb",
			want:     "Windows/NETSISERP/9_0_72_0/NetTLB/CommonQuery50.tlb",
		},
		{
			name:     "exact root path",
			itemPath: "Windows/NETSISERP/9_0_72_0",
			want:     "Windows/NETSISERP/9_0_72_0",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseRCEntry(root, rcListItem{
				Path: tc.itemPath,
				Name: "CommonQuery50.tlb",
			})
			if got.Path != tc.want {
				t.Fatalf("parseRCEntry(%q, %q).Path = %q, want %q", root, tc.itemPath, got.Path, tc.want)
			}
		})
	}
}
