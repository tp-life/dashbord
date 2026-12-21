package objstore

import wbobj "github.com/tp-life/dashbord/pkg/workbench/objstore"

var ErrNotFound = wbobj.ErrNotFound

type (
	CompletedPart       = wbobj.CompletedPart
	ListDelimitedResult = wbobj.ListDelimitedResult
	ObjectInfo          = wbobj.ObjectInfo
	Config              = wbobj.Config
	Client              = wbobj.Client
	ProxyResolver       = wbobj.ProxyResolver
)

func New(cfg Config) (*Client, error) { return wbobj.New(cfg) }
func SetProxyResolver(r ProxyResolver) { wbobj.SetProxyResolver(r) }
