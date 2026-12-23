//go:build darwin && cgo

package secrets

import (
	"errors"

	"github.com/keybase/go-keychain"
)

type keychainBackend struct{}

func newPlatformBackend() backend { return keychainBackend{} }

func (keychainBackend) get(account string) (string, error) {
	q := keychain.NewItem()
	q.SetSecClass(keychain.SecClassGenericPassword)
	q.SetService(Service)
	q.SetAccount(account)
	q.SetMatchLimit(keychain.MatchLimitOne)
	q.SetReturnData(true)
	res, err := keychain.QueryItem(q)
	if err != nil {
		if errors.Is(err, keychain.ErrorItemNotFound) {
			return "", ErrNotFound
		}
		return "", err
	}
	if len(res) == 0 {
		return "", ErrNotFound
	}
	return string(res[0].Data), nil
}

func (keychainBackend) set(account, secret string) error {
	item := keychain.NewGenericPassword(Service, account, "PipeWrench: "+account, []byte(secret), "")
	item.SetSynchronizable(keychain.SynchronizableNo)
	item.SetAccessible(keychain.AccessibleAfterFirstUnlock)
	err := keychain.AddItem(item)
	if errors.Is(err, keychain.ErrorDuplicateItem) {
		q := keychain.NewItem()
		q.SetSecClass(keychain.SecClassGenericPassword)
		q.SetService(Service)
		q.SetAccount(account)
		upd := keychain.NewItem()
		upd.SetData([]byte(secret))
		return keychain.UpdateItem(q, upd)
	}
	return err
}

func (keychainBackend) del(account string) error {
	err := keychain.DeleteGenericPasswordItem(Service, account)
	if errors.Is(err, keychain.ErrorItemNotFound) {
		return nil
	}
	return err
}
