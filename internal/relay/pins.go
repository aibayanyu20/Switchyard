// Package relay deploys and manages Switchyard relays (中转机, v0.7): a
// sing-box shadowsocks-2022 server installed over SSH on a VPS the user
// owns. It knows nothing about the HTTP API (no import of internal/api).
package relay

import "fmt"

// SingBoxVersion is the sing-box release installed on relays. It must equal
// SING_BOX_VERSION in the Makefile and install.sh (pins_test.go).
const SingBoxVersion = "1.14.6"

// SingBoxSHA256 are the sha256 pins of the official linux release tarballs
// (the Makefile's SING_BOX_SHA256_<arch>).
var SingBoxSHA256 = map[string]string{
	"amd64": "273e16c1c7881bee94d71e2e38f5bbb5e14971995fd8dd4e145394bf6d23311b",
	"arm64": "7c38264607307de3d2d715f231833b329d84720da4cfd820400ff7ec7ca0d5ea",
}

// TarballName returns sing-box-<ver>-linux-<arch>.tar.gz.
func TarballName(arch string) string {
	return fmt.Sprintf("sing-box-%s-linux-%s.tar.gz", SingBoxVersion, arch)
}

// DownloadURL returns mirror + the GitHub release URL of the tarball.
func DownloadURL(mirror, arch string) string {
	return mirror + "https://github.com/SagerNet/sing-box/releases/download/v" + SingBoxVersion + "/" + TarballName(arch)
}

// VersionForSHA maps an installed tarball sha256 to its version: the pinned
// version, "" for an empty sha, "unknown" otherwise.
func VersionForSHA(sha string) string {
	if sha == "" {
		return ""
	}
	for _, p := range SingBoxSHA256 {
		if p == sha {
			return SingBoxVersion
		}
	}
	return "unknown"
}
