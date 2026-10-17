package ncommander

import (
	"strconv"
	"testing"
)

func TestPasvRegexParsing(t *testing.T) {
	sampleResp := "227 Entering Passive Mode (192,168,1,100,195,80)"
	matches := pasvRegex.FindStringSubmatch(sampleResp)
	if len(matches) != 7 {
		t.Fatalf("expected 7 matches, got %d", len(matches))
	}

	ip := matches[1] + "." + matches[2] + "." + matches[3] + "." + matches[4]
	if ip != "192.168.1.100" {
		t.Errorf("expected IP 192.168.1.100, got %s", ip)
	}

	p1, _ := strconv.Atoi(matches[5])
	p2, _ := strconv.Atoi(matches[6])
	port := (p1 << 8) + p2
	if port != (195*256 + 80) {
		t.Errorf("expected port %d, got %d", (195*256 + 80), port)
	}
}
