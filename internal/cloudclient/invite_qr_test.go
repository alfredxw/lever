package cloudclient

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestDeviceInviteLinkAndMAC(t *testing.T) {
	qrSecret, err := GenerateInviteSecret()
	if err != nil || len(qrSecret) != 32 {
		t.Fatalf("GenerateInviteSecret: len=%d err=%v", len(qrSecret), err)
	}
	rootPub, _, _ := ed25519.GenerateKey(rand.Reader)
	joinerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)

	link := BuildDeviceInviteLink("https://api.lever.wang/", "inv-123", qrSecret, rootPub, "Alice MacBook")
	parsed, ok := ParseDeviceInviteLink(link)
	if !ok {
		t.Fatalf("ParseDeviceInviteLink failed for %q", link)
	}
	if parsed.ControlPlaneURL != "https://api.lever.wang" || parsed.InviteID != "inv-123" || parsed.InviterName != "Alice MacBook" {
		t.Fatalf("unexpected parsed invite: %+v", parsed)
	}
	if !bytes.Equal(parsed.QRSecret, qrSecret) || !bytes.Equal(parsed.RootPub, rootPub) {
		t.Fatal("parsed secret or rootPub mismatch")
	}

	s1, h1, mac1 := DeriveInviteKeys(qrSecret)
	s2, h2, mac2 := DeriveInviteKeys(parsed.QRSecret)
	if s1 != s2 || h1 != h2 || !bytes.Equal(mac1, mac2) || len(h1) != 64 {
		t.Fatalf("key derivation mismatch: %q vs %q", h1, h2)
	}

	mac := ComputeDeviceInviteMAC(mac1, "inv-123", "dev-phone", joinerPub, "ios", "controller")
	if !VerifyDeviceInviteMAC(mac2, "inv-123", "dev-phone", joinerPub, "ios", "controller", mac) {
		t.Fatal("expected valid MAC")
	}
	if VerifyDeviceInviteMAC(mac2, "inv-123", "dev-phone", otherPub, "ios", "controller", mac) {
		t.Fatal("tampered public key must fail MAC verification")
	}
	if VerifyDeviceInviteMAC(mac2, "inv-123", "dev-phone", joinerPub, "ios", "workstation", mac) {
		t.Fatal("tampered role must fail MAC verification")
	}
}

func TestParseWebQRAuthLinkNativeAndWeb(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	linkWeb := "leverdevice://web-auth?cp=https%3A%2F%2Fapi.lever.wang&id=c1&dev=d1&pub=" + encodeB64URL(pub) + "&name=Chrome"
	reqWeb, ok := ParseWebQRAuthLink(linkWeb)
	if !ok || !reqWeb.IsWebEphemeral() || reqWeb.Platform != "web_ephemeral" || reqWeb.Role != "controller" {
		t.Fatalf("unexpected web QR parse: ok=%v %+v", ok, reqWeb)
	}

	linkNative := "leverdevice://web-auth?cp=https%3A%2F%2Fapi.lever.wang&id=c2&dev=d2&pub=" + encodeB64URL(pub) + "&name=Studio+Mac&plat=darwin&role=workstation"
	reqNative, ok := ParseWebQRAuthLink(linkNative)
	if !ok || reqNative.IsWebEphemeral() || reqNative.Platform != "darwin" || reqNative.Role != "workstation" || reqNative.DeviceName != "Studio Mac" {
		t.Fatalf("unexpected native QR parse: ok=%v %+v", ok, reqNative)
	}

	// Malicious controlPlaneUrl (non-HTTPS non-loopback or path/query injection) must be rejected.
	qrSecret, _ := GenerateInviteSecret()
	for _, badCP := range []string{
		"http://evil.example.com",
		"https://api.lever.wang/evil/path",
		"https://api.lever.wang?x=1",
		"https://api.lever.wang#frag",
		"https://user:pass@api.example.com",
	} {
		badInvite := BuildDeviceInviteLink(badCP, "inv-bad", qrSecret, pub, "Bad")
		if _, ok := ParseDeviceInviteLink(badInvite); ok {
			t.Fatalf("ParseDeviceInviteLink unexpectedly accepted bad cp %q", badCP)
		}
		badWeb := "leverdevice://web-auth?cp=" + badCP + "&id=c3&dev=d3&pub=" + encodeB64URL(pub)
		if _, ok := ParseWebQRAuthLink(badWeb); ok {
			t.Fatalf("ParseWebQRAuthLink unexpectedly accepted bad cp %q", badCP)
		}
	}
}

func encodeB64URL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}
