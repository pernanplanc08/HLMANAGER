//go:build !windows

package winapi

func SetAudioMuteForPIDs(pids map[uint32]bool, mute bool) (int, error) {
	return 0, nil
}
