package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/saumyadip/fc-launcher/internal/servers"
	"github.com/saumyadip/fc-launcher/internal/vault"
)

// GetVault fetches the wrapped vault key, or nil if the account has none yet.
func (c *Client) GetVault(ctx context.Context) (*vault.WrappedKey, error) {
	var res struct {
		Wrapped *vault.WrappedKey `json:"wrapped"`
	}
	if err := c.do(ctx, http.MethodGet, pathVault, nil, &res); err != nil {
		var ae *Error
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return nil, nil
		}
		return nil, err
	}
	return res.Wrapped, nil
}

// PutVault stores the wrapped vault key (create, or replace after a password change).
func (c *Client) PutVault(ctx context.Context, w vault.WrappedKey) error {
	return c.do(ctx, http.MethodPut, pathVault, map[string]any{"wrapped": w}, nil)
}

// Servers returns the servers.Store backed by the account server. The server
// only ever receives encrypted credentials.
func (c *Client) Servers() servers.Store { return remoteStore{c} }

type remoteStore struct{ c *Client }

func (s remoteStore) List(ctx context.Context) ([]servers.Record, error) {
	var res struct {
		Servers []servers.Record `json:"servers"`
	}
	if err := s.c.do(ctx, http.MethodGet, pathServers, nil, &res); err != nil {
		return nil, err
	}
	return res.Servers, nil
}

func (s remoteStore) Save(ctx context.Context, r servers.Record) error {
	return s.c.do(ctx, http.MethodPut, pathServers+"/"+url.PathEscape(r.ID), r, nil)
}

func (s remoteStore) Delete(ctx context.Context, id string) error {
	return s.c.do(ctx, http.MethodDelete, pathServers+"/"+url.PathEscape(id), nil, nil)
}
