//go:build !darwin && !windows

package platform

const InjectTag = 0x44545031

func ScreenSize() (int32, int32)                       { return 1920, 1080 }
func HideCursor() error                                { return nil }
func RestoreCursor(x, y int32)                         {}
func InjectKey(hid uint8, down bool) error             { return nil }
func InjectMouseMove(dx, dy, absX, absY int32) error   { return nil }
func InjectMouseButton(b uint8, d bool, x, y int32) error { return nil }
func InjectScroll(dx, dy int32) error                  { return nil }
