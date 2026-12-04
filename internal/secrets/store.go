// Package secrets stores credentials in the host OS credential service.
package secrets

import (
	"errors"

	"github.com/zalando/go-keyring"
)

const Service = "org.sinapis.credentials"

type Store interface {
	Set(string, string) error
	Get(string) (string, error)
	Delete(string) error
}
type System struct{}

func (System) Set(id, value string) error {
	if len(id) == 0 || len(id) > 128 || len(value) > 2048 {
		return errors.New("credential exceeds platform storage limit")
	}
	return keyring.Set(Service, id, value)
}
func (System) Get(id string) (string, error) { return keyring.Get(Service, id) }
func (System) Delete(id string) error {
	err := keyring.Delete(Service, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
