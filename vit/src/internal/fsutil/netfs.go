package fsutil

import (
	"os"
	"sync"
)

var networkDevices sync.Map // device -> bool

func onNetworkFS(dir string, info os.FileInfo) bool {
	dev, ok := deviceOf(info)
	if !ok {
		return false
	}
	if network, ok := networkDevices.Load(dev); ok {
		return network.(bool)
	}
	network := isNetworkFS(dir)
	networkDevices.Store(dev, network)
	return network
}
