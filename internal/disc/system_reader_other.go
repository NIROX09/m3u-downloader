//go:build !windows

package disc

func NewSystemReader() Reader {
	return UnavailableReader{}
}
