//go:build linux || windows

package cli

import "flitkin/internal/beacon"

func init() {
	advertisePair = beacon.Advertise
	scanPair = beacon.ScanPairs
	beaconAvailable = beacon.Available
}
