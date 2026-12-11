package runtimeui

import "github.com/Kuddev/sinapis/internal/store"

func (b *Backend) downloadOptions() store.Options {
	b.mu.Lock()
	defer b.mu.Unlock()
	options := b.Network
	options.Proxy = b.Proxy
	options.DownloadSource = b.downloadSourceLocked()
	return options
}

func (b *Backend) downloadSourceLocked() string {
	return b.Network.DownloadSource
}

func (b *Backend) downloadCache(root, override string) (*store.Cache, error) {
	options := b.downloadOptions()
	if override != "" {
		options.ProxyMode, options.Proxy, options.ProxyHost, options.ProxyPort = "manual", override, "", ""
	}
	return store.NewWithOptions(root, options)
}
