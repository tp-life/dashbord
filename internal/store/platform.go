package store

import hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"

// LocalHost synthesizes a transient Host descriptor representing the machine running this Dashbord
// process. It is never persisted in the `hosts` table and never emitted to multi-device sync.
func (s *Store) LocalHost() *hostmodel.Host {
	var sudoPass string
	if s != nil {
		sudoPass = s.LocalServicesStore().LocalSudoPassword()
	}
	return hostmodel.LocalHost(sudoPass)
}

func JoinPlatform(goos, arch string) string      { return hostmodel.JoinPlatform(goos, arch) }
func SplitPlatform(p string) (goos, arch string) { return hostmodel.SplitPlatform(p) }
func NormalizePlatforms(s string) string         { return hostmodel.NormalizePlatforms(s) }
func PlatformMatches(platforms, family string) bool {
	return hostmodel.PlatformMatches(platforms, family)
}
