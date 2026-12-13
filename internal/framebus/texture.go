package framebus

const D3D11SharedEnv = "SINAPIS_D3D11_SHARED"

// WantsD3D11Texture is the Windows launch and mapping policy. Only the
// producer's D3D1 tag on a pinned slot can offer a texture for that frame.
func WantsD3D11Texture(arch, setting string) bool {
	return (arch == "amd64" || arch == "arm64") &&
		(setting == "" || setting == "auto" || setting == "1")
}
