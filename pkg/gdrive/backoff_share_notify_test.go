package gdrive

import (
	"net/http"
	"testing"
)

func TestRequiresCertainRetry_PermissionsNotify(t *testing.T) {
	cases := []struct {
		name   string
		method string
		url    string
		want   bool
	}{
		{"permissions notify=false is idempotent", "POST", "https://x/drive/v3/files/F/permissions?sendNotificationEmail=false&supportsAllDrives=true", false},
		{"permissions notify=true needs certain retry", "POST", "https://x/drive/v3/files/F/permissions?sendNotificationEmail=true", true},
		{"permissions notify absent (default true)", "POST", "https://x/drive/v3/files/F/permissions?supportsAllDrives=true", true},
		{"trash stays idempotent", "POST", "https://x/drive/v3/files/F/trash", false},
		{"plain POST needs certain retry", "POST", "https://x/drive/v3/files", true},
		{"GET never", "GET", "https://x/drive/v3/files/F/permissions", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := requiresCertainRetry(req); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
