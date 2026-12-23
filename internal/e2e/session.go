// Package e2e implements the end-to-end authenticated key exchange and AEAD
// record layer used over the ltmesh relay. The relay only sees public
// handshake messages and ciphertext; it never receives session keys.
package e2e

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"ltmesh/internal/identity"
)

const (
	// Version is the E2E handshake and record format version.
	Version = 1

	// SessionIDSize is the relay session identifier size.
	SessionIDSize = 16

	// MaxPlaintext bounds one encrypted IP packet.
	MaxPlaintext = 4096

	nonceSize     = 32
	keySize       = 32
	confirmSize   = 32
	noncePrefix   = 4
	aeadTagSize   = 16
	helloSize     = 1 + 1 + SessionIDSize + 32 + 32 + 32 + nonceSize + ed25519.SignatureSize
	replySize     = 1 + 1 + SessionIDSize + 32 + 32 + 32 + nonceSize + ed25519.SignatureSize + confirmSize
	confirmSizeV1 = 1 + 1 + SessionIDSize + confirmSize
	dataHeader    = 1 + 1 + 8 + 4
	maxCiphertext = MaxPlaintext + aeadTagSize
)

const (
	msgHello   = 1
	msgReply   = 2
	msgConfirm = 3
	msgData    = 4
)

const (
	stateInitiatorHello = iota + 1
	stateInitiatorWaitReply
	stateResponderWaitHello
	stateResponderWaitConfirm
	stateReady
	stateFailed
)

var (
	helloDomain   = []byte("ltmesh-e2e-hello-v1")
	replyDomain   = []byte("ltmesh-e2e-reply-v1")
	replyConfirm  = []byte("ltmesh-e2e-reply-confirm-v1")
	confirmDomain = []byte("ltmesh-e2e-confirm-v1")
)

// Session is one E2E handshake and record-layer state. It is safe for one
// concurrent sender and one concurrent receiver after the handshake.
type Session struct {
	id        *identity.Identity
	peerKey   ed25519.PublicKey
	sessionID [SessionIDSize]byte

	ephPriv *ecdh.PrivateKey
	ephPub  []byte
	nonce   [nonceSize]byte

	hello []byte
	reply []byte

	sendAEAD        cipher.AEAD
	recvAEAD        cipher.AEAD
	sendNoncePrefix []byte
	recvNoncePrefix []byte
	sendConfirmKey  []byte
	recvConfirmKey  []byte

	stateMu sync.Mutex
	state   int
	sendMu  sync.Mutex
	recvMu  sync.Mutex
	sendSeq uint64
	recvSeq uint64
}

// NewInitiator creates the initiator side of a new E2E session. The initiator
// sends Start(), then HandleReply(), then sends the returned Confirm.
func NewInitiator(id *identity.Identity, peerKey ed25519.PublicKey, sessionID [SessionIDSize]byte) (*Session, error) {
	if err := validateIdentityAndPeer(id, peerKey); err != nil {
		return nil, err
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate initiator ephemeral key: %w", err)
	}
	s := &Session{
		id:        id,
		peerKey:   append(ed25519.PublicKey(nil), peerKey...),
		sessionID: sessionID,
		ephPriv:   ephPriv,
		ephPub:    ephPriv.PublicKey().Bytes(),
		state:     stateInitiatorHello,
	}
	if _, err := rand.Read(s.nonce[:]); err != nil {
		return nil, fmt.Errorf("generate initiator nonce: %w", err)
	}
	return s, nil
}

// NewResponder creates the responder side of a new E2E session. The responder
// waits for Hello via HandleHello(), sends the returned Reply, then waits for
// Confirm via HandleConfirm().
func NewResponder(id *identity.Identity, peerKey ed25519.PublicKey, sessionID [SessionIDSize]byte) (*Session, error) {
	if err := validateIdentityAndPeer(id, peerKey); err != nil {
		return nil, err
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate responder ephemeral key: %w", err)
	}
	s := &Session{
		id:        id,
		peerKey:   append(ed25519.PublicKey(nil), peerKey...),
		sessionID: sessionID,
		ephPriv:   ephPriv,
		ephPub:    ephPriv.PublicKey().Bytes(),
		state:     stateResponderWaitHello,
	}
	if _, err := rand.Read(s.nonce[:]); err != nil {
		return nil, fmt.Errorf("generate responder nonce: %w", err)
	}
	return s, nil
}

func validateIdentityAndPeer(id *identity.Identity, peerKey ed25519.PublicKey) error {
	if id == nil || len(id.Private) != ed25519.PrivateKeySize || len(id.Public) != ed25519.PublicKeySize {
		return errors.New("valid identity is required")
	}
	if len(peerKey) != ed25519.PublicKeySize {
		return errors.New("peer public key is required")
	}
	return nil
}

// Start builds the initiator Hello message.
func (s *Session) Start() ([]byte, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.state != stateInitiatorHello {
		return nil, fmt.Errorf("e2e: Start in state %d", s.state)
	}
	hello := make([]byte, helloSize)
	hello[0] = Version
	hello[1] = msgHello
	copy(hello[2:18], s.sessionID[:])
	copy(hello[18:50], s.id.Public)
	copy(hello[50:82], s.peerKey)
	copy(hello[82:114], s.ephPub)
	copy(hello[114:146], s.nonce[:])
	signature := ed25519.Sign(s.id.Private, append(append([]byte(nil), helloDomain...), hello[:146]...))
	copy(hello[146:], signature)
	s.hello = append([]byte(nil), hello...)
	s.state = stateInitiatorWaitReply
	return hello, nil
}

// HandleHello verifies the initiator Hello and returns the responder Reply.
func (s *Session) HandleHello(hello []byte) ([]byte, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.state != stateResponderWaitHello {
		return nil, fmt.Errorf("e2e: HandleHello in state %d", s.state)
	}
	if len(hello) != helloSize {
		return nil, fmt.Errorf("e2e: Hello length %d, want %d", len(hello), helloSize)
	}
	if hello[0] != Version || hello[1] != msgHello {
		return nil, errors.New("e2e: invalid Hello version or type")
	}
	if !equalBytes(hello[2:18], s.sessionID[:]) {
		return nil, errors.New("e2e: Hello session ID mismatch")
	}
	if !equalBytes(hello[18:50], s.peerKey) || !equalBytes(hello[50:82], s.id.Public) {
		return nil, errors.New("e2e: Hello identity mismatch")
	}
	if !ed25519.Verify(s.peerKey, append(append([]byte(nil), helloDomain...), hello[:146]...), hello[146:]) {
		return nil, errors.New("e2e: invalid Hello signature")
	}
	peerEph, err := ecdh.X25519().NewPublicKey(hello[82:114])
	if err != nil {
		return nil, fmt.Errorf("e2e: invalid initiator ephemeral key: %w", err)
	}
	shared, err := s.ephPriv.ECDH(peerEph)
	if err != nil {
		return nil, fmt.Errorf("e2e: initiator ECDH: %w", err)
	}
	initiatorNonce := hello[114:146]
	keys, err := deriveKeys(shared, s.sessionID, initiatorNonce, s.nonce[:], false)
	if err != nil {
		return nil, err
	}
	zero(shared)
	s.sendAEAD = keys.sendAEAD
	s.recvAEAD = keys.recvAEAD
	s.sendNoncePrefix = keys.sendNoncePrefix
	s.recvNoncePrefix = keys.recvNoncePrefix
	s.sendConfirmKey = keys.sendConfirmKey
	s.recvConfirmKey = keys.recvConfirmKey

	reply := make([]byte, replySize)
	reply[0] = Version
	reply[1] = msgReply
	copy(reply[2:18], s.sessionID[:])
	copy(reply[18:50], s.peerKey)
	copy(reply[50:82], s.id.Public)
	copy(reply[82:114], s.ephPub)
	copy(reply[114:146], s.nonce[:])
	replySignature := ed25519.Sign(s.id.Private, append(append(append([]byte(nil), replyDomain...), hello...), reply[:146]...))
	copy(reply[146:210], replySignature)
	replyConfirmInput := sha256.Sum256(append(append(append([]byte(nil), replyConfirm...), hello...), reply[:210]...))
	replyConfirmMAC := hmacSHA256(s.sendConfirmKey, replyConfirmInput[:])
	copy(reply[210:], replyConfirmMAC)

	s.hello = append([]byte(nil), hello...)
	s.reply = append([]byte(nil), reply...)
	s.ephPriv = nil
	s.state = stateResponderWaitConfirm
	return reply, nil
}

// HandleReply verifies the responder Reply and returns the initiator Confirm.
func (s *Session) HandleReply(reply []byte) ([]byte, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.state != stateInitiatorWaitReply {
		return nil, fmt.Errorf("e2e: HandleReply in state %d", s.state)
	}
	if len(reply) != replySize {
		return nil, fmt.Errorf("e2e: Reply length %d, want %d", len(reply), replySize)
	}
	if reply[0] != Version || reply[1] != msgReply {
		return nil, errors.New("e2e: invalid Reply version or type")
	}
	if !equalBytes(reply[2:18], s.sessionID[:]) {
		return nil, errors.New("e2e: Reply session ID mismatch")
	}
	if !equalBytes(reply[18:50], s.id.Public) || !equalBytes(reply[50:82], s.peerKey) {
		return nil, errors.New("e2e: Reply identity mismatch")
	}
	signatureInput := append(append(append([]byte(nil), replyDomain...), s.hello...), reply[:146]...)
	if !ed25519.Verify(s.peerKey, signatureInput, reply[146:210]) {
		return nil, errors.New("e2e: invalid Reply signature")
	}
	peerEph, err := ecdh.X25519().NewPublicKey(reply[82:114])
	if err != nil {
		return nil, fmt.Errorf("e2e: invalid responder ephemeral key: %w", err)
	}
	shared, err := s.ephPriv.ECDH(peerEph)
	if err != nil {
		return nil, fmt.Errorf("e2e: responder ECDH: %w", err)
	}
	keys, err := deriveKeys(shared, s.sessionID, s.nonce[:], reply[114:146], true)
	if err != nil {
		return nil, err
	}
	zero(shared)
	replyConfirmInput := sha256.Sum256(append(append(append([]byte(nil), replyConfirm...), s.hello...), reply[:210]...))
	expectedReplyConfirm := hmacSHA256(keys.recvConfirmKey, replyConfirmInput[:])
	if !hmac.Equal(expectedReplyConfirm, reply[210:]) {
		return nil, errors.New("e2e: invalid responder key confirmation")
	}
	s.sendAEAD = keys.sendAEAD
	s.recvAEAD = keys.recvAEAD
	s.sendNoncePrefix = keys.sendNoncePrefix
	s.recvNoncePrefix = keys.recvNoncePrefix
	s.sendConfirmKey = keys.sendConfirmKey
	s.recvConfirmKey = keys.recvConfirmKey

	confirm := make([]byte, confirmSizeV1)
	confirm[0] = Version
	confirm[1] = msgConfirm
	copy(confirm[2:18], s.sessionID[:])
	confirmInput := sha256.Sum256(append(append(append([]byte(nil), confirmDomain...), s.hello...), reply...))
	copy(confirm[18:], hmacSHA256(s.sendConfirmKey, confirmInput[:]))
	s.reply = append([]byte(nil), reply...)
	s.ephPriv = nil
	s.sendConfirmKey = nil
	s.recvConfirmKey = nil
	s.hello = nil
	s.reply = nil
	s.state = stateReady
	return confirm, nil
}

// HandleConfirm verifies the initiator Confirm and marks the responder ready.
func (s *Session) HandleConfirm(confirm []byte) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.state != stateResponderWaitConfirm {
		return fmt.Errorf("e2e: HandleConfirm in state %d", s.state)
	}
	if len(confirm) != confirmSizeV1 {
		return fmt.Errorf("e2e: Confirm length %d, want %d", len(confirm), confirmSizeV1)
	}
	if confirm[0] != Version || confirm[1] != msgConfirm {
		return errors.New("e2e: invalid Confirm version or type")
	}
	if !equalBytes(confirm[2:18], s.sessionID[:]) {
		return errors.New("e2e: Confirm session ID mismatch")
	}
	confirmInput := sha256.Sum256(append(append(append([]byte(nil), confirmDomain...), s.hello...), s.reply...))
	expected := hmacSHA256(s.recvConfirmKey, confirmInput[:])
	if !hmac.Equal(expected, confirm[18:]) {
		return errors.New("e2e: invalid initiator key confirmation")
	}
	s.state = stateReady
	s.sendConfirmKey = nil
	s.recvConfirmKey = nil
	s.hello = nil
	s.reply = nil
	return nil
}

// Ready reports whether the handshake completed successfully.
func (s *Session) Ready() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.state == stateReady
}

// SessionID returns the session identifier.
func (s *Session) SessionID() [SessionIDSize]byte {
	return s.sessionID
}

// Seal encrypts one IP packet into an E2E data frame.
func (s *Session) Seal(plaintext []byte) ([]byte, error) {
	if len(plaintext) > MaxPlaintext {
		return nil, fmt.Errorf("e2e: plaintext %d bytes exceeds maximum %d", len(plaintext), MaxPlaintext)
	}
	s.stateMu.Lock()
	ready := s.state == stateReady
	s.stateMu.Unlock()
	if !ready {
		return nil, errors.New("e2e: session is not ready")
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.sendSeq == ^uint64(0) {
		s.fail()
		return nil, errors.New("e2e: send sequence exhausted")
	}
	sequence := s.sendSeq
	nonce := makeNonce(s.sendNoncePrefix, sequence)
	frame := make([]byte, dataHeader, dataHeader+len(plaintext)+aeadTagSize)
	frame[0] = Version
	frame[1] = msgData
	binary.BigEndian.PutUint64(frame[2:10], sequence)
	binary.BigEndian.PutUint32(frame[10:14], uint32(len(plaintext)+aeadTagSize))
	aad := makeAAD(frame[:dataHeader], s.sessionID)
	ciphertext := s.sendAEAD.Seal(nil, nonce, plaintext, aad)
	frame = append(frame, ciphertext...)
	s.sendSeq++
	return frame, nil
}

// Open decrypts one E2E data frame. Sequence numbers must be strictly
// increasing with no gaps, duplicates, or reordering.
func (s *Session) Open(frame []byte) ([]byte, error) {
	s.stateMu.Lock()
	ready := s.state == stateReady
	s.stateMu.Unlock()
	if !ready {
		return nil, errors.New("e2e: session is not ready")
	}
	if len(frame) < dataHeader {
		return nil, errors.New("e2e: truncated data frame")
	}
	if frame[0] != Version || frame[1] != msgData {
		return nil, errors.New("e2e: invalid data frame version or type")
	}
	sequence := binary.BigEndian.Uint64(frame[2:10])
	ciphertextLen := binary.BigEndian.Uint32(frame[10:14])
	if ciphertextLen > maxCiphertext {
		return nil, fmt.Errorf("e2e: ciphertext %d bytes exceeds maximum %d", ciphertextLen, maxCiphertext)
	}
	if len(frame) != dataHeader+int(ciphertextLen) {
		return nil, errors.New("e2e: data frame length mismatch")
	}
	s.recvMu.Lock()
	defer s.recvMu.Unlock()
	if sequence != s.recvSeq {
		s.fail()
		return nil, fmt.Errorf("e2e: unexpected sequence %d, want %d", sequence, s.recvSeq)
	}
	nonce := makeNonce(s.recvNoncePrefix, sequence)
	aad := makeAAD(frame[:dataHeader], s.sessionID)
	plaintext, err := s.recvAEAD.Open(nil, nonce, frame[dataHeader:], aad)
	if err != nil {
		s.fail()
		return nil, fmt.Errorf("e2e: AEAD authentication failed: %w", err)
	}
	if len(plaintext) > MaxPlaintext {
		s.fail()
		return nil, errors.New("e2e: decrypted plaintext exceeds maximum")
	}
	s.recvSeq++
	return plaintext, nil
}

func (s *Session) fail() {
	s.stateMu.Lock()
	s.state = stateFailed
	s.stateMu.Unlock()
}

type keyMaterial struct {
	sendAEAD        cipher.AEAD
	recvAEAD        cipher.AEAD
	sendNoncePrefix []byte
	recvNoncePrefix []byte
	sendConfirmKey  []byte
	recvConfirmKey  []byte
}

func deriveKeys(shared []byte, sessionID [SessionIDSize]byte, initiatorNonce, responderNonce []byte, initiator bool) (keyMaterial, error) {
	salt := make([]byte, 0, SessionIDSize+len(initiatorNonce)+len(responderNonce))
	salt = append(salt, sessionID[:]...)
	salt = append(salt, initiatorNonce...)
	salt = append(salt, responderNonce...)
	i2rKey, err := hkdf.Key(sha256.New, shared, salt, "ltmesh-e2e-v1 i2r key", keySize)
	if err != nil {
		return keyMaterial{}, fmt.Errorf("e2e: derive i2r key: %w", err)
	}
	r2iKey, err := hkdf.Key(sha256.New, shared, salt, "ltmesh-e2e-v1 r2i key", keySize)
	if err != nil {
		return keyMaterial{}, fmt.Errorf("e2e: derive r2i key: %w", err)
	}
	i2rNonce, err := hkdf.Key(sha256.New, shared, salt, "ltmesh-e2e-v1 i2r nonce", noncePrefix)
	if err != nil {
		return keyMaterial{}, fmt.Errorf("e2e: derive i2r nonce prefix: %w", err)
	}
	r2iNonce, err := hkdf.Key(sha256.New, shared, salt, "ltmesh-e2e-v1 r2i nonce", noncePrefix)
	if err != nil {
		return keyMaterial{}, fmt.Errorf("e2e: derive r2i nonce prefix: %w", err)
	}
	i2rConfirm, err := hkdf.Key(sha256.New, shared, salt, "ltmesh-e2e-v1 i2r confirm", confirmSize)
	if err != nil {
		return keyMaterial{}, fmt.Errorf("e2e: derive i2r confirm key: %w", err)
	}
	r2iConfirm, err := hkdf.Key(sha256.New, shared, salt, "ltmesh-e2e-v1 r2i confirm", confirmSize)
	if err != nil {
		return keyMaterial{}, fmt.Errorf("e2e: derive r2i confirm key: %w", err)
	}
	i2rAEAD, err := newGCM(i2rKey)
	if err != nil {
		return keyMaterial{}, err
	}
	r2iAEAD, err := newGCM(r2iKey)
	if err != nil {
		return keyMaterial{}, err
	}
	if initiator {
		return keyMaterial{
			sendAEAD:        i2rAEAD,
			recvAEAD:        r2iAEAD,
			sendNoncePrefix: i2rNonce,
			recvNoncePrefix: r2iNonce,
			sendConfirmKey:  i2rConfirm,
			recvConfirmKey:  r2iConfirm,
		}, nil
	}
	return keyMaterial{
		sendAEAD:        r2iAEAD,
		recvAEAD:        i2rAEAD,
		sendNoncePrefix: r2iNonce,
		recvNoncePrefix: i2rNonce,
		sendConfirmKey:  r2iConfirm,
		recvConfirmKey:  i2rConfirm,
	}, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("e2e: create AES cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("e2e: create AES-GCM: %w", err)
	}
	return aead, nil
}

func makeNonce(prefix []byte, sequence uint64) []byte {
	nonce := make([]byte, 12)
	copy(nonce[:noncePrefix], prefix)
	binary.BigEndian.PutUint64(nonce[noncePrefix:], sequence)
	return nonce
}

func makeAAD(header []byte, sessionID [SessionIDSize]byte) []byte {
	aad := make([]byte, 0, len(header)+SessionIDSize)
	aad = append(aad, header...)
	aad = append(aad, sessionID[:]...)
	return aad
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

func equalBytes(a, b []byte) bool {
	return hmac.Equal(a, b)
}

func zero(data []byte) {
	for i := range data {
		data[i] = 0
	}
}
