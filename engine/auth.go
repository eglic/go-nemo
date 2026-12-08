// SPDX-License-Identifier: MIT

package engine

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
)

// passwdValue is a salted one-way password digest. The salt is database-local
// and generated at creation; changing the salt invalidates all stored PASSWD
// values by design.
func (d *DB) passwdValue(password string) Value {
	if d == nil || d.passwordSalt == "" {
		return NullValue()
	}
	sum := sha256.Sum256([]byte(d.passwordSalt + ":" + password))
	return StringValue("sha256$" + hex.EncodeToString(sum[:]))
}

func md5Value(s string) Value {
	sum := md5sum(s)
	return StringValue(hex.EncodeToString(sum[:]))
}

func sha1Value(s string) Value {
	sum := sha1sum(s)
	return StringValue(hex.EncodeToString(sum[:]))
}

func md5sum(s string) [16]byte  { return md5.Sum([]byte(s)) }
func sha1sum(s string) [20]byte { return sha1.Sum([]byte(s)) }
