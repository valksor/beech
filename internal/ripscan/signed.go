package ripscan

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os/exec"
	"time"
)

// These offsets belong to the exact macOS arm64 Ripwire 0.7.3 binary.
const (
	linkeditStart      = 62963712
	linkeditCommandAt  = 1440
	linkeditVMSizeAt   = linkeditCommandAt + 32
	linkeditFileSizeAt = linkeditCommandAt + 48
	signatureCommandAt = 1912
	signatureSizeAt    = signatureCommandAt + 12
	signatureStart     = 68194288
	signedCodeSHA256   = "34793a1d07e4229f81c8057d315a9b80a0bd9aecd18fe0ed3dfd2d1adf349405"
)

func pinnedLayout(header []byte) bool {
	const (
		headerSize    = 32
		magic64       = 0xfeedfacf
		arm64         = 0x0100000c
		executable    = 2
		segment64     = 0x19
		codeSignature = 0x1d
		loadCommands  = 19
	)
	le := binary.LittleEndian
	if len(header) != signatureSizeAt+4 || le.Uint32(header) != magic64 || le.Uint32(header[4:]) != arm64 ||
		le.Uint32(header[12:]) != executable || le.Uint32(header[16:]) != loadCommands ||
		le.Uint32(header[20:]) != uint32(len(header)-headerSize) {
		return false
	}

	at := headerSize
	var linkedit, signature bool
	for range loadCommands {
		if len(header)-at < 8 {
			return false
		}
		kind, size := le.Uint32(header[at:]), int(le.Uint32(header[at+4:]))
		if size < 8 || size%8 != 0 || size > len(header)-at {
			return false
		}
		switch {
		case at == linkeditCommandAt:
			if kind != segment64 || size != 72 || string(header[at+8:at+24]) != "__LINKEDIT\x00\x00\x00\x00\x00\x00" ||
				le.Uint64(header[at+40:]) != linkeditStart {
				return false
			}
			linkedit = true
		case kind == codeSignature:
			if at != signatureCommandAt || size != 16 || le.Uint32(header[at+8:]) != signatureStart {
				return false
			}
			signature = true
		}
		at += size
	}
	return at == len(header) && linkedit && signature
}

func signedCodeDigest(file io.ReaderAt, size int64) string {
	var header [signatureSizeAt + 4]byte
	if size <= signatureStart {
		return ""
	}
	if _, err := file.ReadAt(header[:], 0); err != nil || !pinnedLayout(header[:]) {
		return ""
	}

	le := binary.LittleEndian
	signatureSize := int64(le.Uint32(header[signatureSizeAt:]))
	linkeditSize := uint64(signatureStart - linkeditStart + signatureSize)
	const page = 16 * 1024
	if signatureSize != size-signatureStart ||
		le.Uint64(header[linkeditFileSizeAt:]) != linkeditSize ||
		le.Uint64(header[linkeditVMSizeAt:]) != (linkeditSize+page-1)&^(page-1) {
		return ""
	}

	// Signing changes only these sizes and the signature at EOF. The digest pins every other byte.
	clear(header[linkeditVMSizeAt : linkeditVMSizeAt+8])
	clear(header[linkeditFileSizeAt : linkeditFileSizeAt+8])
	clear(header[signatureSizeAt:])
	h := sha256.New()
	_, _ = h.Write(header[:]) // reason: hash writes never fail
	remaining := signatureStart - int64(len(header))
	if n, err := io.Copy(h, io.NewSectionReader(file, int64(len(header)), remaining)); err != nil || n != remaining {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func verifySignature(ctx context.Context, program string) error {
	return runSignatureCheck(ctx, deadline, "/usr/bin/codesign", "--verify", "--strict", "--", program)
}

func runSignatureCheck(ctx context.Context, timeout time.Duration, verifier string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err := exec.CommandContext(ctx, verifier, args...).Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("could not verify the bundled Ripwire signature (%w). Reinstall the complete Beech bundle", err)
	}
	return nil
}
