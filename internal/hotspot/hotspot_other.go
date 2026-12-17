//go:build !windows

package hotspot

func Query() (Status, error)       { return Status{}, ErrUnsupported }
func Start(Config) (Status, error) { return Status{}, ErrUnsupported }
func Stop() (Status, error)        { return Status{}, ErrUnsupported }
