package library

import (
	"crypto/sha256"
	"encoding/hex"
)

// ThumbPath is where the small copy of the cover stored at key is kept.
func ThumbPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return ".thumbs/" + hex.EncodeToString(sum[:16]) + ".jpg"
}
