//go:build !linux

package gamepadproxy

import "fmt"

func newPool(int) (*Pool, error) {
	return nil, fmt.Errorf("virtual gamepad slots require Linux uinput")
}
