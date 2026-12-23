//go:build windows

package secrets

import (
	"errors"

	"github.com/danieljoos/wincred"
)

type wincredBackend struct{}

func newPlatformBackend() backend { return wincredBackend{} }

func target(account string) string { return Service + ":" + account }

func (wincredBackend) get(account string) (string, error) {
	c, err := wincred.GetGenericCredential(target(account))
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return "", ErrNotFound
		}
		return "", err
	}
	return string(c.CredentialBlob), nil
}

func (wincredBackend) set(account, secret string) error {
	c := wincred.NewGenericCredential(target(account))
	c.CredentialBlob = []byte(secret)
	c.Persist = wincred.PersistLocalMachine
	c.UserName = account
	return c.Write()
}

func (wincredBackend) del(account string) error {
	c, err := wincred.GetGenericCredential(target(account))
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return nil
		}
		return err
	}
	return c.Delete()
}
