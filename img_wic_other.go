//go:build !windows

package main

import (
	"errors"
	"image"
)

// wicDecode は Windows 以外では使えない (decodeImage が Go の復号に戻る)
func wicDecode(path string, scale float64) (image.Image, error) {
	return nil, errors.New("WIC は Windows だけ")
}
