// SPDX-License-Identifier: GPL-3.0-or-later
// Adapted from ACSM Input v0.1.1, Copyright (c) 2021-2026 Leseratte10.
// Ported to Go on 2026-12-17. See NOTICE for details.

// Package adept fulfills ACSM tickets with an existing device activation.
package adept

import (
	"bytes"
	"cmp"
	"crypto/rsa"
	"crypto/sha1" // #nosec G505 -- ADEPT request signatures require SHA-1.
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash"
	"math"
	"slices"
	"strings"

	"github.com/beevik/etree"
)

const ns = "http://ns.adobe.com/adept"

func parse(data []byte) (*etree.Element, error) {
	doc := etree.NewDocument()
	doc.ReadSettings.ValidateInput = true
	// etree's validator treats even a final newline as an extra XML token.
	if err := doc.ReadFromBytes(bytes.TrimRight(data, " \t\r\n")); err != nil {
		return nil, err
	}
	if len(doc.ChildElements()) != 1 || doc.Root().NamespaceURI() != ns {
		return nil, errors.New("invalid ADEPT document")
	}
	return doc.Root(), nil
}

func document(tag string) *etree.Element {
	root := etree.NewElement("adept:" + tag)
	root.CreateAttr("xmlns:adept", ns)
	return root
}

func encode(root *etree.Element) ([]byte, error) {
	doc := etree.NewDocument()
	doc.CreateProcInst("xml", `version="1.0" encoding="UTF-8"`)
	doc.SetRoot(root)
	return doc.WriteToBytes()
}

func add(parent *etree.Element, tag, value string) *etree.Element {
	e := parent.CreateElement("adept:" + tag)
	if value != "" {
		e.SetText(value)
	}
	return e
}

func child(parent *etree.Element, tags ...string) *etree.Element {
	for _, tag := range tags {
		if parent == nil {
			return nil
		}
		var found *etree.Element
		for e := range parent.SelectElementsSeq(tag) {
			if e.NamespaceURI() == ns {
				found = e
				break
			}
		}
		parent = found
	}
	return parent
}

func value(parent *etree.Element, tags ...string) string {
	if e := child(parent, tags...); e != nil {
		return strings.TrimSpace(e.Text())
	}
	return ""
}

// Keep inherited namespace declarations when moving the signed token from
// the server's response into a standalone rights document.
func standalone(token *etree.Element) *etree.Element {
	out := token.Copy()
	for ancestor := token.Parent(); ancestor != nil; ancestor = ancestor.Parent() {
		for _, a := range ancestor.Attr {
			if (a.Space == "xmlns" || a.FullKey() == "xmlns") && out.SelectAttr(a.FullKey()) == nil {
				out.CreateAttr(a.FullKey(), a.Value)
			}
		}
	}
	return out
}

func attributeNS(a etree.Attr) string {
	// XML defines this prefix implicitly, even without an xmlns declaration.
	if a.Space == "xml" {
		return "http://www.w3.org/XML/1998/namespace"
	}
	return a.NamespaceURI()
}

// ADEPT uses a binary encoding of the XML tree, not the serialized XML.
// Strings have a two-byte big-endian length. Prefixes and comments are ignored.
func hashNode(h hash.Hash, node *etree.Element) error {
	if node.NamespaceURI() == ns && (node.Tag == "hmac" || node.Tag == "signature") {
		return nil
	}
	var encodingErr error
	write := func(tag byte, parts ...string) {
		h.Write([]byte{tag})
		for _, s := range parts {
			size := len(s)
			if size > math.MaxUint16 {
				encodingErr = errors.New("ADEPT XML field exceeds 65535 bytes")
				return
			}
			h.Write(binary.BigEndian.AppendUint16(nil, uint16(size)))
			h.Write([]byte(s))
		}
	}
	write(1, node.NamespaceURI(), node.Tag)
	attrs := slices.Clone(node.Attr)
	slices.SortFunc(attrs, func(a, b etree.Attr) int {
		return cmp.Or(strings.Compare(attributeNS(a), attributeNS(b)), strings.Compare(a.Key, b.Key))
	})
	for _, a := range attrs {
		if a.Space != "xmlns" && a.FullKey() != "xmlns" {
			write(5, attributeNS(a), a.Key, a.Value)
		}
	}
	if encodingErr != nil {
		return encodingErr
	}
	write(2)
	var text strings.Builder
	flush := func() {
		// Match the distributor's Java whitespace and 32767-byte text chunks.
		s := strings.Trim(text.String(), "\t\n\r \u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2008\u2009\u200a\u2028\u2029\u205f\u3000")
		for len(s) != 0 {
			n := min(len(s), 32767)
			write(4, s[:n])
			s = s[n:]
		}
		text.Reset()
	}
	for _, t := range node.Child {
		switch c := t.(type) {
		case *etree.CharData:
			text.WriteString(c.Data)
		case *etree.Element:
			flush()
			if err := hashNode(h, c); err != nil {
				return err
			}
		}
	}
	flush()
	write(3)
	return encodingErr
}

func sign(key *rsa.PrivateKey, request *etree.Element) error {
	h := sha1.New() // #nosec G401 -- The distributor verifies the protocol-defined SHA-1 digest.
	if err := hashNode(h, request); err != nil {
		return err
	}
	// The wire format requires PKCS#1 v1.5 over the raw SHA-1 digest.
	sig, err := rsa.SignPKCS1v15(nil, key, 0, h.Sum(nil))
	if err != nil {
		return err
	}
	add(request, "signature", base64.StdEncoding.EncodeToString(sig))
	return nil
}
