//go:build !linux

package platform

func CloseCodex() error {
	return nil
}

func CloseAgy() error {
	return nil
}
