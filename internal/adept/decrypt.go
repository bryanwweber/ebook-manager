// SPDX-License-Identifier: GPL-3.0-only
// ADEPT processing adapted from DeDRM. See NOTICE.

package adept

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/beevik/etree"
)

// ErrProcessing is safe to log. Never expose license data or parser errors.
var ErrProcessing = errors.New("downloaded book could not be decrypted, check activation and book format")

func (b *licensedBook) process(ctx context.Context) error {
	in, err := os.Open(b.path)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(b.path), ".processed-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	defer out.Close()
	switch filepath.Ext(b.path) {
	case ".epub":
		err = b.decryptEPUB(ctx, in, info.Size(), out)
	case ".pdf":
		err = b.decryptPDF(ctx, in, info.Size(), out)
	default:
		return ErrProcessing
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(out.Name(), b.path)
}

// ACSM Input stores a shared PKCS#8 license key in the activation. It is
// separate from the vendor-specific PKCS#12 credentials for signing requests.
func (b *licensedBook) bookKey() ([]byte, error) {
	der, err := base64.StdEncoding.DecodeString(value(b.activation.xml, "credentials", "privateLicenseKey"))
	if err != nil {
		return nil, err
	}
	var key *rsa.PrivateKey
	if parsed, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		key, _ = parsed.(*rsa.PrivateKey)
	} else {
		key, _ = x509.ParsePKCS1PrivateKey(der)
	}
	wrapped := child(b.token, "encryptedKey")
	if key == nil || wrapped == nil {
		return nil, ErrProcessing
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(wrapped.Text()))
	if err != nil {
		return nil, err
	}
	kind := wrapped.SelectAttrValue("keyType", "0")
	n, err := strconv.ParseUint(kind, 10, 64)
	if err != nil {
		return nil, err
	}
	if n > 2 {
		data, err = unwrapHardened(b.token, kind, int(n%16), data)
		if err != nil {
			return nil, err
		}
	}
	if len(data) != key.Size() {
		return nil, ErrProcessing
	}
	return rsa.DecryptPKCS1v15(nil, key, data)
}

// RMSDK 10 adds an AES envelope around the RSA ciphertext.
func unwrapHardened(token *etree.Element, kind string, rem int, data []byte) ([]byte, error) {
	var iv [aes.BlockSize]byte
	for _, field := range []string{"resource", "device", "fulfillment"} {
		id := strings.TrimPrefix(value(token, field), "urn:uuid:")
		if field == "fulfillment" && len(id) > 36 {
			id = id[:36]
		}
		raw, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
		if err != nil || len(raw) != len(iv) {
			return nil, ErrProcessing
		}
		for i := range iv {
			iv[i] ^= raw[i]
		}
	}
	h := sha256.Sum256([]byte(kind))
	var key [aes.BlockSize]byte
	n := copy(key[:], h[2*rem:16+rem])
	copy(key[n:], h[rem:2*rem])
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return decryptCBC(block, iv[:], data)
}

func decryptCBC(block cipher.Block, iv, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, ErrProcessing
	}
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(data, data)
	padding := int(data[len(data)-1])
	if padding == 0 || padding > aes.BlockSize {
		return nil, ErrProcessing
	}
	for _, p := range data[len(data)-padding:] {
		if int(p) != padding {
			return nil, ErrProcessing
		}
	}
	return data[:len(data)-padding], nil
}
