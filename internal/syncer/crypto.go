package syncer

import wbsyncer "github.com/tp-life/dashbord/pkg/workbench/syncer"

const (
	ProtocolVersion    = wbsyncer.ProtocolVersion
	DefaultPBKDF2Iters = wbsyncer.DefaultPBKDF2Iters
)

var (
	NamespaceUUID       = wbsyncer.NamespaceUUID
	ErrInvalidPassphrase = wbsyncer.ErrInvalidPassphrase
	ErrKeyEpochMismatch  = wbsyncer.ErrKeyEpochMismatch
)

type MetaFile = wbsyncer.MetaFile

func DeterministicUUID5(parts ...string) string { return wbsyncer.DeterministicUUID5(parts...) }
func DeriveKey(passphrase string, salt []byte, iterations int) []byte {
	return wbsyncer.DeriveKey(passphrase, salt, iterations)
}
func NewMetaFile(passphrase string, keyEpoch, iterations int) (MetaFile, []byte, error) {
	return wbsyncer.NewMetaFile(passphrase, keyEpoch, iterations)
}
func VerifyMeta(meta MetaFile, passphrase string) ([]byte, error) {
	return wbsyncer.VerifyMeta(meta, passphrase)
}
func Seal(key []byte, objectKey string, plain []byte) ([]byte, error) {
	return wbsyncer.Seal(key, objectKey, plain)
}
func Open(key []byte, objectKey string, ciphertext []byte) ([]byte, error) {
	return wbsyncer.Open(key, objectKey, ciphertext)
}
func CanonicalHash(v any) (string, error) { return wbsyncer.CanonicalHash(v) }
