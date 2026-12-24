//go:build linux && !android

package secretstore

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	secretServiceBus        = "org.freedesktop.secrets"
	secretServicePath       = dbus.ObjectPath("/org/freedesktop/secrets")
	secretServiceIface      = "org.freedesktop.Secret.Service"
	secretCollectionDefault = dbus.ObjectPath("/org/freedesktop/secrets/aliases/default")
	secretCollectionIface   = "org.freedesktop.Secret.Collection"
	secretItemIface         = "org.freedesktop.Secret.Item"
	secretSessionIface      = "org.freedesktop.Secret.Session"
	linuxServiceAttr        = "lever-local-vault"
	linuxDBusTimeout        = 1500 * time.Millisecond
)

type dbusSecret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

type linuxSecretServiceProvider struct{}

func newPlatformKEKProvider(_ string) KEKProvider {
	return linuxSecretServiceProvider{}
}

func (linuxSecretServiceProvider) Source() string { return KEKSourceLinuxSecretService }

func (linuxSecretServiceProvider) Available() (bool, string) {
	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
		return false, "no D-Bus session bus (headless environment)"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false, fmt.Sprintf("D-Bus session unavailable: %v", err)
	}
	defer conn.Close()

	var hasOwner bool
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, secretServiceBus).Store(&hasOwner); err != nil || !hasOwner {
		return false, "org.freedesktop.secrets service not running"
	}
	var locked dbus.Variant
	coll := conn.Object(secretServiceBus, secretCollectionDefault)
	if err := coll.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, secretCollectionIface, "Locked").Store(&locked); err != nil {
		return false, "default Secret Service collection unavailable"
	}
	if isLocked, ok := locked.Value().(bool); ok && isLocked {
		return false, "default Secret Service keyring is locked"
	}
	return true, ""
}

func openPlainSession(ctx context.Context, conn *dbus.Conn) (dbus.ObjectPath, func(), error) {
	svc := conn.Object(secretServiceBus, secretServicePath)
	var out dbus.Variant
	var session dbus.ObjectPath
	if err := svc.CallWithContext(ctx, secretServiceIface+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&out, &session); err != nil {
		return "", nil, err
	}
	cleanup := func() {
		cCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_ = conn.Object(secretServiceBus, session).CallWithContext(cCtx, secretSessionIface+".Close", 0).Err
	}
	return session, cleanup, nil
}

func itemAttrs(account string) map[string]string {
	return map[string]string{
		"service": linuxServiceAttr,
		"account": account,
	}
}

func (linuxSecretServiceProvider) Load(account string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), linuxDBusTimeout)
	defer cancel()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, false, err
	}
	defer conn.Close()

	session, closeSession, err := openPlainSession(ctx, conn)
	if err != nil {
		return nil, false, err
	}
	defer closeSession()

	svc := conn.Object(secretServiceBus, secretServicePath)
	var unlocked, locked []dbus.ObjectPath
	if err := svc.CallWithContext(ctx, secretServiceIface+".SearchItems", 0, itemAttrs(account)).Store(&unlocked, &locked); err != nil {
		return nil, false, err
	}
	if len(unlocked) == 0 {
		if len(locked) > 0 {
			return nil, false, errors.New("secret item is locked in Secret Service")
		}
		return nil, false, nil
	}

	var sec dbusSecret
	item := conn.Object(secretServiceBus, unlocked[0])
	if err := item.CallWithContext(ctx, secretItemIface+".GetSecret", 0, session).Store(&sec); err != nil {
		return nil, false, err
	}
	defer wipeBytes(sec.Value)

	raw := strings.TrimSpace(string(sec.Value))
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != kekSize {
		return nil, false, fmt.Errorf("invalid KEK stored in Secret Service")
	}
	return decoded, true, nil
}

func (linuxSecretServiceProvider) Save(account string, key []byte) error {
	if len(key) != kekSize {
		return fmt.Errorf("expected %d-byte KEK", kekSize)
	}
	ctx, cancel := context.WithTimeout(context.Background(), linuxDBusTimeout)
	defer cancel()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()

	session, closeSession, err := openPlainSession(ctx, conn)
	if err != nil {
		return err
	}
	defer closeSession()

	props := map[string]dbus.Variant{
		secretItemIface + ".Label":      dbus.MakeVariant("Lever Local Vault"),
		secretItemIface + ".Attributes": dbus.MakeVariant(itemAttrs(account)),
	}
	hexBytes := []byte(hex.EncodeToString(key))
	defer wipeBytes(hexBytes)

	sec := dbusSecret{
		Session:     session,
		Parameters:  []byte{},
		Value:       hexBytes,
		ContentType: "text/plain",
	}

	coll := conn.Object(secretServiceBus, secretCollectionDefault)
	var item, prompt dbus.ObjectPath
	if err := coll.CallWithContext(ctx, secretCollectionIface+".CreateItem", 0, props, sec, true).Store(&item, &prompt); err != nil {
		return err
	}
	if prompt != "" && prompt != "/" {
		return errors.New("Secret Service requires interactive unlock")
	}
	return nil
}

func (linuxSecretServiceProvider) Delete(account string) error {
	ctx, cancel := context.WithTimeout(context.Background(), linuxDBusTimeout)
	defer cancel()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()

	svc := conn.Object(secretServiceBus, secretServicePath)
	var unlocked, locked []dbus.ObjectPath
	if err := svc.CallWithContext(ctx, secretServiceIface+".SearchItems", 0, itemAttrs(account)).Store(&unlocked, &locked); err != nil {
		return err
	}
	for _, p := range unlocked {
		var prompt dbus.ObjectPath
		_ = conn.Object(secretServiceBus, p).CallWithContext(ctx, secretItemIface+".Delete", 0).Store(&prompt)
	}
	return nil
}
