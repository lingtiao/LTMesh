package rendezvous

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

const defaultRequestTimeout = 5 * time.Second

// Client is one authenticated QUIC connection to a rendezvous server. It uses
// a caller-owned quic.Transport so the same UDP socket can later be used for
// peer hole punching and direct QUIC connections.
type Client struct {
	conn     *quic.Conn
	identity *identity.Identity
}

// Dial connects to a rendezvous server using the caller's shared transport.
// The server's Ed25519 public key is pinned; the client presents its own
// self-signed Ed25519 certificate for server-side authentication.
func Dial(ctx context.Context, transport *quic.Transport, serverAddr *net.UDPAddr, id *identity.Identity, serverKey ed25519.PublicKey) (*Client, error) {
	if transport == nil {
		return nil, errors.New("QUIC transport is required")
	}
	if serverAddr == nil {
		return nil, errors.New("rendezvous server address is required")
	}
	if id == nil {
		return nil, errors.New("identity is required")
	}
	if len(serverKey) != ed25519.PublicKeySize {
		return nil, errors.New("pinned rendezvous server key is required")
	}
	tlsConf, err := id.TLSConfigWithALPN(false, serverKey, ALPN)
	if err != nil {
		return nil, err
	}
	conn, err := transport.Dial(ctx, serverAddr, tlsConf, clientQUICConfig())
	if err != nil {
		return nil, fmt.Errorf("dial rendezvous %s: %w", serverAddr, err)
	}
	return &Client{conn: conn, identity: id}, nil
}

// Register publishes this node's name and advertised direct UDP listen address.
// The server derives the node public key from the authenticated TLS client
// certificate and returns the address it observed for this UDP socket.
func (c *Client) Register(ctx context.Context, name, listen string) (NodeInfo, error) {
	resp, err := c.do(ctx, Request{
		Version: Version,
		Type:    TypeRegister,
		Name:    name,
		Listen:  listen,
	})
	if err != nil {
		return NodeInfo{}, err
	}
	if resp.Type != TypeRegistered || resp.Node == nil {
		return NodeInfo{}, fmt.Errorf("unexpected rendezvous register response type %q", resp.Type)
	}
	if err := ValidateNodeInfo(*resp.Node); err != nil {
		return NodeInfo{}, fmt.Errorf("invalid rendezvous register response: %w", err)
	}
	if resp.Node.PublicKey != c.identity.PublicKeyHex() {
		return NodeInfo{}, errors.New("rendezvous register response has the wrong node public key")
	}
	return *resp.Node, nil
}

// Query asks the rendezvous server for the metadata of an explicitly selected
// peer public key. The caller must already be registered on this connection.
func (c *Client) Query(ctx context.Context, peerKey ed25519.PublicKey) (NodeInfo, error) {
	if len(peerKey) != ed25519.PublicKeySize {
		return NodeInfo{}, errors.New("peer public key is required")
	}
	peerHex := hex.EncodeToString(peerKey)
	resp, err := c.do(ctx, Request{
		Version: Version,
		Type:    TypeQuery,
		PeerKey: peerHex,
	})
	if err != nil {
		return NodeInfo{}, err
	}
	if resp.Type != TypePeer || resp.Peer == nil {
		return NodeInfo{}, fmt.Errorf("unexpected rendezvous query response type %q", resp.Type)
	}
	if err := ValidateNodeInfo(*resp.Peer); err != nil {
		return NodeInfo{}, fmt.Errorf("invalid rendezvous query response: %w", err)
	}
	if resp.Peer.PublicKey != peerHex {
		return NodeInfo{}, errors.New("rendezvous query response has the wrong peer public key")
	}
	return *resp.Peer, nil
}

// Close closes the rendezvous QUIC connection. The shared UDP transport is
// owned by the caller and is not closed here.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.CloseWithError(0, "closed")
}

// RemoteAddr returns the rendezvous server's UDP address.
func (c *Client) RemoteAddr() string {
	if c == nil || c.conn == nil {
		return ""
	}
	return c.conn.RemoteAddr().String()
}

func (c *Client) do(ctx context.Context, req Request) (Response, error) {
	if c == nil || c.conn == nil {
		return Response{}, errors.New("rendezvous client is closed")
	}
	deadline := requestDeadline(ctx, defaultRequestTimeout)
	reqCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	stream, err := c.conn.OpenStreamSync(reqCtx)
	if err != nil {
		return Response{}, fmt.Errorf("open rendezvous stream: %w", err)
	}
	defer stream.Close()
	if err := stream.SetReadDeadline(deadline); err != nil {
		return Response{}, fmt.Errorf("set rendezvous read deadline: %w", err)
	}
	if err := stream.SetWriteDeadline(deadline); err != nil {
		return Response{}, fmt.Errorf("set rendezvous write deadline: %w", err)
	}
	if err := WriteMessage(stream, req); err != nil {
		return Response{}, fmt.Errorf("write rendezvous request: %w", err)
	}
	var resp Response
	if err := ReadMessage(stream, &resp); err != nil {
		return Response{}, fmt.Errorf("read rendezvous response: %w", err)
	}
	if resp.Version != Version {
		return resp, fmt.Errorf("rendezvous response version %d, want %d", resp.Version, Version)
	}
	if !resp.Authenticated {
		return resp, errors.New("rendezvous server did not authenticate this client")
	}
	if !resp.OK {
		return resp, &ServerError{Code: resp.ErrorCode, Message: resp.Error}
	}
	return resp, nil
}

func requestDeadline(ctx context.Context, timeout time.Duration) time.Time {
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	return deadline
}

func clientQUICConfig() *quic.Config {
	return &quic.Config{
		EnableDatagrams:       false,
		MaxIdleTimeout:        90 * time.Second,
		KeepAlivePeriod:       20 * time.Second,
		HandshakeIdleTimeout:  5 * time.Second,
		MaxIncomingStreams:    -1,
		MaxIncomingUniStreams: -1,
	}
}
