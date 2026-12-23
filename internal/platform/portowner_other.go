//go:build !darwin && !windows

package platform

func portOwnerInfo(int) (OwnerInfo, error) { return OwnerInfo{}, nil }
