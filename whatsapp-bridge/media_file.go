package main

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxMediaNameBytes = 230
	maxMessageIDBytes = 64
	maxExtensionBytes = 16
)

// mediaPaths returns where a message's media lives under chatDir. named
// carries the message ID, because WhatsApp media has no name of its own and
// two messages from the same second would otherwise share a file. legacy is
// the name used before that, without the ID.
func mediaPaths(chatDir, filename, messageID string) (named, legacy string, err error) {
	legacy, err = safeChildPath(chatDir, filename)
	if err != nil {
		return "", "", err
	}
	named, err = safeChildPath(chatDir, nameWithMessageID(filepath.Base(legacy), messageID))
	return named, legacy, err
}

func nameWithMessageID(filename, messageID string) string {
	extension := filepath.Ext(filename)
	if len(extension) > maxExtensionBytes {
		extension = ""
	}
	stem := strings.TrimSuffix(filename, extension)
	suffix := "_" + plainMessageID(messageID) + extension
	return truncateToBytes(stem, maxMediaNameBytes-len(suffix)) + suffix
}

func plainMessageID(messageID string) string {
	plain := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '-':
			return r
		}
		return '_'
	}, messageID)
	return truncateToBytes(plain, maxMessageIDBytes)
}

func truncateToBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// cachedMedia finds the message's media on disk. A file under the legacy name
// may belong to another message, so it counts only when its checksum matches.
// A message stored without a checksum cannot be downloaded again, and keeps
// its legacy file.
func cachedMedia(chatDir, filename, messageID string, fileSHA256 []byte) (string, bool) {
	named, legacy, err := mediaPaths(chatDir, filename, messageID)
	if err != nil {
		return "", false
	}
	if isRegularFile(named) {
		return named, true
	}
	if isRegularFile(legacy) && (len(fileSHA256) == 0 || hasChecksum(legacy, fileSHA256)) {
		return legacy, true
	}
	return "", false
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func hasChecksum(path string, want []byte) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return false
	}
	return bytes.Equal(sum.Sum(nil), want)
}
