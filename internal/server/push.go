package server

// Web Push (RFC 8030/8291/8292) with the standard library only: VAPID-signed
// requests carrying an aes128gcm-encrypted payload. The VAPID key is made on
// first run and kept in DATA_DIR/vapid.key.

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"qtrading/internal/engine"
)

var b64 = base64.RawURLEncoding

type pusher struct {
	key    *ecdsa.PrivateKey
	pub    string // uncompressed public key, base64url (the applicationServerKey)
	client *http.Client
}

func newPusher(dataDir string) (*pusher, error) {
	p := filepath.Join(dataDir, "vapid.key")
	var key *ecdsa.PrivateKey
	if b, err := os.ReadFile(p); err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, errors.New("vapid.key is corrupt")
		}
		if key, err = x509.ParseECPrivateKey(blk.Bytes); err != nil {
			return nil, err
		}
	} else {
		if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			return nil, err
		}
		der, _ := x509.MarshalECPrivateKey(key)
		if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
			return nil, err
		}
	}
	ek, err := key.PublicKey.ECDH()
	if err != nil {
		return nil, err
	}
	return &pusher{key: key, pub: b64.EncodeToString(ek.Bytes()), client: &http.Client{Timeout: 15 * time.Second}}, nil
}

// send delivers one notification. gone reports a subscription the push
// service no longer knows (to be dropped).
func (p *pusher) send(sub engine.PushSub, payload []byte) (gone bool, err error) {
	body, err := encrypt(sub, payload)
	if err != nil {
		return false, err
	}
	u, err := url.Parse(sub.Endpoint)
	if err != nil {
		return true, err
	}
	jwt, err := p.vapid(u.Scheme + "://" + u.Host)
	if err != nil {
		return false, err
	}
	req, _ := http.NewRequest("POST", sub.Endpoint, bytes.NewReader(body))
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+p.pub)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "3600")
	req.Header.Set("Urgency", "high")
	res, err := p.client.Do(req)
	if err != nil {
		return false, err
	}
	res.Body.Close()
	switch {
	case res.StatusCode == 404 || res.StatusCode == 410:
		return true, fmt.Errorf("push: %s", res.Status)
	case res.StatusCode >= 300:
		return false, fmt.Errorf("push: %s", res.Status)
	}
	return false, nil
}

// vapid is the ES256 JWT for one push service origin.
func (p *pusher) vapid(aud string) (string, error) {
	h := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	c, _ := json.Marshal(map[string]any{"aud": aud, "exp": time.Now().Add(12 * time.Hour).Unix(), "sub": "https://rookie100100.github.io"})
	in := h + "." + b64.EncodeToString(c)
	sum := sha256.Sum256([]byte(in))
	r, s, err := ecdsa.Sign(rand.Reader, p.key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return in + "." + b64.EncodeToString(sig), nil
}

// encrypt builds an RFC 8291 aes128gcm body for the subscription.
func encrypt(sub engine.PushSub, msg []byte) ([]byte, error) {
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	return encryptWith(sub, msg, as, salt)
}

func encryptWith(sub engine.PushSub, msg []byte, as *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	dec := func(s string) ([]byte, error) {
		s = strings.TrimRight(s, "=")
		if b, err := b64.DecodeString(s); err == nil {
			return b, nil
		}
		return base64.RawStdEncoding.DecodeString(s)
	}
	uaRaw, err := dec(sub.P256dh)
	if err != nil {
		return nil, err
	}
	auth, err := dec(sub.Auth)
	if err != nil {
		return nil, err
	}
	ua, err := ecdh.P256().NewPublicKey(uaRaw)
	if err != nil {
		return nil, err
	}
	secret, err := as.ECDH(ua)
	if err != nil {
		return nil, err
	}
	asPub := as.PublicKey().Bytes()
	info := append(append([]byte("WebPush: info\x00"), uaRaw...), asPub...)
	ikm, err := hkdf.Key(sha256.New, secret, auth, string(info), 32)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	blk, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(blk)
	ct := gcm.Seal(nil, nonce, append(msg, 2), nil) // 0x02: last (only) record
	out := make([]byte, 0, 86+len(ct))
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, 4096)
	out = append(out, byte(len(asPub)))
	out = append(out, asPub...)
	return append(out, ct...), nil
}

// notify sends notes in the background, dropping dead subscriptions.
func (s *Server) notify(notes []engine.Note, subs map[int64][]engine.PushSub) {
	if s.push == nil {
		return
	}
	for _, n := range notes {
		payload, _ := json.Marshal(map[string]string{"title": n.Title, "body": n.Body, "tag": n.Tag, "url": n.URL})
		for _, sub := range subs[n.UserID] {
			go func(sub engine.PushSub) {
				gone, err := s.push.send(sub, payload)
				if err != nil {
					log.Printf("push to user %d: %v", n.UserID, err)
				}
				if gone {
					s.mu.Lock()
					s.x.DropPush(sub.Endpoint)
					s.mu.Unlock()
				}
			}(sub)
		}
	}
}
