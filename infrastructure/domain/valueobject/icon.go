package valueobject

// Icon is one image a host served as its site icon. Bytes and MIME are
// already sniffed by the fetching adapter; domain code carries the pair
// without interpreting the bytes.
type Icon struct {
	Bytes []byte
	MIME  string
}
