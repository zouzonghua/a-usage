//go:build !linux

package platform

func QuiesceCodex(_ string) error {
	return nil
}

func CloseAgy() error {
	return nil
}
