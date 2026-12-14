package remoteproto

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
)

type PushRegistration struct {
	Token                    string  `json:"token"`
	Key                      []byte  `json:"key"`
	Platform                 string  `json:"platform,omitempty"`
	Environment              string  `json:"environment,omitempty"`
	Locale                   string  `json:"locale,omitempty"`
	SilenceWhenDesktopActive *bool   `json:"silenceWhenDesktopActive,omitempty"`
	NotifyRequests           *bool   `json:"notifyRequests,omitempty"`
	NotifyAlerts             *bool   `json:"notifyAlerts,omitempty"`
	NotifyResults            *bool   `json:"notifyResults,omitempty"`
	NotifyFailures           *bool   `json:"notifyFailures,omitempty"`
	LiveActivityMode         *string `json:"liveActivityMode,omitempty"`
	LiveActivitySilence      *bool   `json:"liveActivitySilence,omitempty"`
}

type LiveActivityBaseline struct {
	Phase          string `json:"phase,omitempty"`
	RunningCount   int    `json:"runningCount,omitempty"`
	WaitingCount   int    `json:"waitingCount,omitempty"`
	CompletedCount int    `json:"completedCount,omitempty"`
	FailedCount    int    `json:"failedCount,omitempty"`
	StartedAt      int64  `json:"startedAt,omitempty"`
}

type LiveActivityRegistration struct {
	ActivityID  string                `json:"activityId"`
	DeviceID    string                `json:"deviceId,omitempty"`
	SessionID   string                `json:"sessionId,omitempty"`
	RunID       string                `json:"runId,omitempty"`
	Token       string                `json:"token,omitempty"`
	Scope       string                `json:"scope,omitempty"`
	Environment string                `json:"environment,omitempty"`
	State       *LiveActivityBaseline `json:"state,omitempty"`
}

type LiveActivityStartRegistration struct {
	Token       string `json:"token"`
	Environment string `json:"environment,omitempty"`
}

// The phone shares its notification key only with its own paired Hub.
// The optional delivery relay and platform receive a generic alert plus
// an opaque route which the app can open on LAN even when the Hub is down.
type PushEnvelope struct {
	Kind    string `json:"kind"`
	Tag     string `json:"tag"`
	Payload string `json:"payload"`
}

func pushCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("invalid notification key")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(b)
}
func SealPush(n PushNotice, key []byte) (PushEnvelope, error) {
	box, err := pushCipher(key)
	if err != nil {
		return PushEnvelope{}, err
	}
	data, err := json.Marshal(n)
	if err != nil {
		return PushEnvelope{}, err
	}
	sealed := box.Seal(nil, nil, data, []byte("lever-push-v1"))
	tagKey := n.HubID + "/" + n.SpaceID + "/" + n.DeviceID + "/" + n.RunID + "/" + n.RequestID
	if n.NoticeID != "" {
		tagKey += "/" + n.NoticeID
	}
	return PushEnvelope{Kind: n.Kind, Tag: Digest([]byte(tagKey)), Payload: base64.RawURLEncoding.EncodeToString(sealed)}, nil
}
func OpenPush(payload string, key []byte) (PushNotice, error) {
	var n PushNotice
	box, err := pushCipher(key)
	if err != nil {
		return n, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return n, err
	}
	data, err := box.Open(nil, nil, raw, []byte("lever-push-v1"))
	if err != nil {
		return n, err
	}
	err = Decode(data, &n)
	return n, err
}
