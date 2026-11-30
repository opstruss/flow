package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// CommentID is the id of a comment of the flow on an issue, for a purpose:
// the same one each time, so that a post that was cut off is made again
// rather than twice. It is a UUID of version 4, as trackers take from a
// caller, whose second half follows from the first, so that OwnComment
// knows it.
func CommentID(issue, purpose string) string {
	sum := sha256.Sum256([]byte("opstruss-flow comment\n" + issue + "\n" + purpose))
	var id [16]byte
	copy(id[:8], sum[:8])
	id[6] = 0x40 | id[6]&0x0f
	copy(id[8:], ownHalf(issue, id[:8]))
	h := hex.EncodeToString(id[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:])
}

// ownHalf is the second half of an id of CommentID with the first half.
func ownHalf(issue string, first []byte) []byte {
	sum := sha256.Sum256([]byte("opstruss-flow own comment\n" + issue + "\n" + hex.EncodeToString(first)))
	sum[0] = 0x80 | sum[0]&0x3f
	return sum[:8]
}

// OwnComment reports whether a comment of an issue is one of the flow, by
// its id.
func OwnComment(issue, id string) bool {
	b, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	return err == nil && len(b) == 16 && bytes.Equal(b[8:], ownHalf(issue, b[:8]))
}
