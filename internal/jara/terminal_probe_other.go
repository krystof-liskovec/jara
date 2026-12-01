//go:build !linux && !darwin

package jara

func parseOSCBackground([]byte) (terminalRGB, bool) { return terminalRGB{}, false }

func parseOSCColor(string) (terminalRGB, bool) { return terminalRGB{}, false }
