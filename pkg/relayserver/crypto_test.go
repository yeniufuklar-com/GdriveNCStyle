package relayserver

import (
	"crypto/rand"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

func testMasterKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestEnvelopeCipher_RoundTripAndWrongKey(t *testing.T) {
	k1 := testMasterKey(t)
	k2 := testMasterKey(t)

	c1, err := NewEnvelopeCipher(k1)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := NewEnvelopeCipher(k2)
	if err != nil {
		t.Fatal(err)
	}

	in := CredentialEnvelope{
		Src: cloudrelay.RemoteSpec{
			Type:         "ftp",
			Params:       map[string]any{"host": "ftp.example.com", "user": "anon"},
			PlainSecrets: map[string]string{"pass": "super-secret-pass"},
		},
		Dst: cloudrelay.RemoteSpec{
			Type:   "drive",
			Params: map[string]any{"token": `{"refresh_token":"rt-123"}`},
		},
		DriveAccountKey: "acc-1",
		HostKey:         "ftp://ftp.example.com:21",
	}

	blob, err := c1.Encrypt(in)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}

	out, err := c1.Decrypt(blob)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if out.Src.PlainSecrets["pass"] != "super-secret-pass" || out.DriveAccountKey != "acc-1" || out.HostKey != in.HostKey {
		t.Fatalf("unexpected decrypted envelope: %+v", out)
	}

	if _, err := c2.Decrypt(blob); err == nil {
		t.Fatal("expected decryption failure with wrong master key")
	}
}

func TestArgon2idPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("StrongPass!2026")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	ok, err := VerifyPassword("StrongPass!2026", hash)
	if err != nil || !ok {
		t.Fatalf("expected valid password verification, ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword("WrongPass", hash)
	if err != nil || ok {
		t.Fatalf("expected wrong password rejection, ok=%v err=%v", ok, err)
	}
}

func TestSupervisorToken_SignVerifyAndVersionRevocation(t *testing.T) {
	key := testMasterKey(t)
	now := time.Now().UTC()

	tok, err := SignSupervisorToken(key, SupervisorClaims{
		Version:   1,
		ClientID:  "pc-1",
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}

	claims, err := VerifySupervisorToken(key, tok, 1, now)
	if err != nil {
		t.Fatalf("expected valid token: %v", err)
	}
	if claims.ClientID != "pc-1" || claims.Version != 1 {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Rotating password version invalidates existing tokens immediately.
	if _, err := VerifySupervisorToken(key, tok, 2, now); err == nil {
		t.Fatal("expected token invalidation after version bump")
	}

	// Expired token is rejected.
	if _, err := VerifySupervisorToken(key, tok, 1, now.Add(2*time.Hour)); err == nil {
		t.Fatal("expected expired token rejection")
	}

	// Wrong signing key is rejected.
	if _, err := VerifySupervisorToken(testMasterKey(t), tok, 1, now); err == nil {
		t.Fatal("expected token rejection with wrong key")
	}
}

func TestLoadOrGenerateMasterKey(t *testing.T) {
	dir := t.TempDir()
	k1, err := LoadOrGenerateMasterKey(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	k2, err := LoadOrGenerateMasterKey(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if string(k1) != string(k2) || len(k1) != 32 {
		t.Fatalf("expected persisted 32-byte key to match")
	}
}
