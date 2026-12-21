package extsub

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"
)

func TestIsHappLink(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"happ://crypt/abc", true},
		{"happ://crypt2/abc", true},
		{"happ://crypt3/abc", true},
		{"happ://crypt4/abc", true},
		{"happ://crypt5/abc", true},
		{"vless://abc", false},
		{"https://example.com/sub", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsHappLink(tc.in); got != tc.want {
			t.Errorf("IsHappLink(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestCrypt1to4RSAKeys(t *testing.T) {
	// Verify that embedded RSA keys can encrypt and decrypt payloads with PKCS1v15.
	for i := 0; i < 4; i++ {
		key, err := happRSAKey(i)
		if err != nil {
			t.Fatalf("happRSAKey(%d) failed: %v", i, err)
		}
		secretText := []byte("vless://11111111-2222-3333-4444-555555555555@example.com:443#KeyTest")
		cipher, err := rsa.EncryptPKCS1v15(rand.Reader, &key.PublicKey, secretText) //nolint:staticcheck // Happ protocol requires RSA PKCS#1 v1.5
		if err != nil {
			t.Fatalf("rsa.EncryptPKCS1v15 failed for key %d: %v", i, err)
		}
		b64Payload := base64.StdEncoding.EncodeToString(cipher)

		prefix := []string{"happ://crypt/", "happ://crypt2/", "happ://crypt3/", "happ://crypt4/"}[i]
		decrypted, err := DecryptHapp(prefix + b64Payload)
		if err != nil {
			t.Fatalf("DecryptHapp(%s...) failed: %v", prefix, err)
		}
		if string(decrypted) != string(secretText) {
			t.Errorf("key %d decrypted mismatch: got %q, want %q", i, string(decrypted), string(secretText))
		}
	}
}

// Exercise the entire crypt5 import offline, with a test-only marker.
func TestHappCrypt5Import(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	crypt5Mu.Lock()
	old := crypt5Keys
	crypt5Keys = map[string]string{"TEST": base64.StdEncoding.EncodeToString(der)}
	crypt5Mu.Unlock()
	t.Cleanup(func() { crypt5Mu.Lock(); crypt5Keys = old; crypt5Mu.Unlock() })
	material := make([]byte, chacha20poly1305.KeySize+chacha20poly1305.NonceSize)
	rand.Read(material)
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, &key.PublicKey, material) //nolint:staticcheck // Happ format
	if err != nil {
		t.Fatal(err)
	}
	aead, err := chacha20poly1305.New(material[:chacha20poly1305.KeySize])
	if err != nil {
		t.Fatal(err)
	}
	const link = "trojan://example@example.org:443#Test"
	payload := aead.Seal(append([]byte("TEST"), wrapped...), material[chacha20poly1305.KeySize:], []byte(link+"\n"+link), nil)
	decode := func() []Endpoint {
		return ParseAll(Decode([]byte("happ://crypt5/" + base64.StdEncoding.EncodeToString(payload))))
	}
	if endpoints := decode(); len(endpoints) != 1 || endpoints[0].Link != link {
		t.Fatal("expected one deduplicated endpoint")
	}
	payload[len(payload)-1] ^= 1
	if len(decode()) != 0 {
		t.Fatal("accepted corrupt subscription")
	}
}
