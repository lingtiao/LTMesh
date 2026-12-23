// Package p2p implements the shared UDP socket, authenticated hole-punch
// probes, candidate selection, and direct QUIC peer connection for P2A.
package p2p

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"ltmesh/internal/identity"
)

const (
	probeVersion       = 1
	probeTypeRequest   = 1
	probeTypeResponse  = 2
	probeTimestampSkew = 30 * time.Second
	probeNonceSize     = 16
	probeHeaderSize    = 12 + 1 + 1 + 32 + 32 + 8 + probeNonceSize
	probePacketSize    = probeHeaderSize + ed25519.SignatureSize
)

var (
	// The first byte 0x00 cannot be a valid QUIC long-header or short-header
	// packet, so probes are unambiguously distinguishable from QUIC traffic.
	probeMagic  = [12]byte{0x00, 'L', 'T', 'M', 'E', 'S', 'H', 'P', 'R', 'O', 'B', 'E'}
	probeDomain = []byte("ltmesh-p2p-probe-v1")

	errNotProbe     = errors.New("not a ltmesh hole-punch probe")
	errInvalidProbe = errors.New("invalid ltmesh hole-punch probe")
)

type probe struct {
	Type      byte
	Sender    ed25519.PublicKey
	Recipient ed25519.PublicKey
	Timestamp time.Time
	Nonce     [probeNonceSize]byte
	Signature []byte
}

// isProbePacket reports whether packet starts with the probe magic. Malformed
// packets with the magic are still intercepted and dropped by the probe loop.
func isProbePacket(packet []byte) bool {
	return len(packet) >= len(probeMagic) && bytes.Equal(packet[:len(probeMagic)], probeMagic[:])
}

func encodeProbe(id *identity.Identity, peerKey ed25519.PublicKey, typ byte, now time.Time) ([]byte, error) {
	if id == nil || len(id.Private) != ed25519.PrivateKeySize || len(id.Public) != ed25519.PublicKeySize {
		return nil, errors.New("valid identity is required")
	}
	if len(peerKey) != ed25519.PublicKeySize {
		return nil, errors.New("peer public key is required")
	}
	if typ != probeTypeRequest && typ != probeTypeResponse {
		return nil, fmt.Errorf("invalid probe type %d", typ)
	}
	var nonce [probeNonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("generate probe nonce: %w", err)
	}
	packet := make([]byte, probePacketSize)
	copy(packet[0:12], probeMagic[:])
	packet[12] = probeVersion
	packet[13] = typ
	copy(packet[14:46], id.Public)
	copy(packet[46:78], peerKey)
	binary.BigEndian.PutUint64(packet[78:86], uint64(now.Unix()))
	copy(packet[86:102], nonce[:])
	signature := ed25519.Sign(id.Private, probeSignedBytes(packet[:probeHeaderSize]))
	copy(packet[probeHeaderSize:], signature)
	return packet, nil
}

func decodeProbe(packet []byte, localKey, peerKey ed25519.PublicKey, now time.Time) (probe, error) {
	return decodeProbeAllowed(packet, localKey, []ed25519.PublicKey{peerKey}, now)
}

func decodeProbeAllowed(packet []byte, localKey ed25519.PublicKey, allowed []ed25519.PublicKey, now time.Time) (probe, error) {
	if !isProbePacket(packet) {
		return probe{}, errNotProbe
	}
	if len(packet) != probePacketSize {
		return probe{}, fmt.Errorf("%w: length %d, want %d", errInvalidProbe, len(packet), probePacketSize)
	}
	if packet[12] != probeVersion {
		return probe{}, fmt.Errorf("%w: version %d", errInvalidProbe, packet[12])
	}
	typ := packet[13]
	if typ != probeTypeRequest && typ != probeTypeResponse {
		return probe{}, fmt.Errorf("%w: type %d", errInvalidProbe, typ)
	}
	sender := ed25519.PublicKey(append([]byte(nil), packet[14:46]...))
	recipient := ed25519.PublicKey(append([]byte(nil), packet[46:78]...))
	if len(localKey) != ed25519.PublicKeySize || !bytes.Equal(recipient, localKey) {
		return probe{}, fmt.Errorf("%w: unexpected recipient", errInvalidProbe)
	}
	senderAllowed := false
	for _, peerKey := range allowed {
		if len(peerKey) == ed25519.PublicKeySize && bytes.Equal(sender, peerKey) {
			senderAllowed = true
			break
		}
	}
	if !senderAllowed {
		return probe{}, fmt.Errorf("%w: unexpected sender", errInvalidProbe)
	}
	if now.IsZero() {
		now = time.Now()
	}
	timestamp := time.Unix(int64(binary.BigEndian.Uint64(packet[78:86])), 0)
	if skew := now.Sub(timestamp); skew > probeTimestampSkew || skew < -probeTimestampSkew {
		return probe{}, fmt.Errorf("%w: timestamp outside allowed window", errInvalidProbe)
	}
	signature := packet[probeHeaderSize:]
	if !ed25519.Verify(sender, probeSignedBytes(packet[:probeHeaderSize]), signature) {
		return probe{}, fmt.Errorf("%w: bad signature", errInvalidProbe)
	}
	var nonce [probeNonceSize]byte
	copy(nonce[:], packet[86:102])
	return probe{
		Type:      typ,
		Sender:    sender,
		Recipient: recipient,
		Timestamp: timestamp,
		Nonce:     nonce,
		Signature: append([]byte(nil), signature...),
	}, nil
}

func probeSignedBytes(header []byte) []byte {
	signed := make([]byte, 0, len(probeDomain)+len(header))
	signed = append(signed, probeDomain...)
	signed = append(signed, header...)
	return signed
}
