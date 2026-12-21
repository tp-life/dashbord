package store

import deployrecords "github.com/tp-life/dashbord/modules/deploy/records"

// The flagship store is the deploy module's persistence port.
var _ deployrecords.Records = (*Store)(nil)
