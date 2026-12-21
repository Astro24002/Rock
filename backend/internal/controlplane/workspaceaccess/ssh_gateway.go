package workspaceaccess

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

// SSHGateway is a restricted jump host. The client authenticates to the Workspace
// itself with its own private key; no private user key enters the platform.
type SSHGateway struct {
	Service         *Service
	HostKey         ssh.Signer
	DialContext     func(context.Context, string, string) (net.Conn, error)
	RecheckInterval time.Duration
}

func (g *SSHGateway) Serve(ctx context.Context, listener net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	active := make(chan struct{}, 128)
	var workers sync.WaitGroup
	go func() { <-ctx.Done(); _ = listener.Close() }()
	defer func() { cancel(); _ = listener.Close(); workers.Wait() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case active <- struct{}{}:
			workers.Add(1)
			go func() { defer workers.Done(); defer func() { <-active }(); g.serveConn(ctx, conn) }()
		default:
			_ = conn.Close()
		}
	}
}
func (g *SSHGateway) serveConn(ctx context.Context, raw net.Conn) {
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	config := &ssh.ServerConfig{MaxAuthTries: 3, PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		id, err := uuid.Parse(meta.User())
		if err != nil || id == uuid.Nil || meta.User() != id.String() {
			return nil, ErrDenied
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, err = g.Service.AuthorizeSSH(check, id, ssh.FingerprintSHA256(key)); err != nil {
			return nil, ErrDenied
		}
		return &ssh.Permissions{Extensions: map[string]string{"fingerprint": ssh.FingerprintSHA256(key)}}, nil
	}}
	config.AddHostKey(g.HostKey)
	conn, channels, requests, err := ssh.NewServerConn(raw, config)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = raw.SetDeadline(time.Time{})
	id, err := uuid.Parse(conn.User())
	if err != nil {
		return
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	grant, err := g.Service.AuthorizeSSH(check, id, conn.Permissions.Extensions["fingerprint"])
	cancel()
	if err != nil {
		return
	}
	lifetime, stop := context.WithTimeout(ctx, 30*time.Minute)
	defer stop()
	go func() { <-lifetime.Done(); _ = conn.Close() }()
	go func() {
		for request := range requests {
			_ = request.Reply(request.Type == "keepalive@openssh.com", nil)
		}
	}()
	interval := g.RecheckInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	go func() {
		timer := time.NewTicker(interval)
		defer timer.Stop()
		for {
			select {
			case <-lifetime.Done():
				return
			case <-timer.C:
				check, cancel := context.WithTimeout(lifetime, 5*time.Second)
				current, err := g.Service.AuthorizeSSH(check, id, grant.Fingerprint)
				cancel()
				if err != nil || current != grant {
					stop()
					return
				}
			}
		}
	}()
	for channel := range channels {
		var target struct {
			Host       string
			Port       uint32
			Origin     string
			OriginPort uint32
		}
		if channel.ChannelType() != "direct-tcpip" || ssh.Unmarshal(channel.ExtraData(), &target) != nil || net.JoinHostPort(target.Host, fmt.Sprint(target.Port)) != grant.Target {
			_ = channel.Reject(ssh.Prohibited, "only the authorized Workspace SSH endpoint is permitted")
			continue
		}
		check, cancel := context.WithTimeout(lifetime, 5*time.Second)
		current, err := g.Service.AuthorizeSSH(check, id, grant.Fingerprint)
		cancel()
		if err != nil || current != grant {
			_ = channel.Reject(ssh.Prohibited, "Workspace access expired")
			return
		}
		dial := g.DialContext
		if dial == nil {
			dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
		}
		upstream, err := dial(lifetime, "tcp", grant.DialTarget)
		if err != nil {
			_ = channel.Reject(ssh.ConnectionFailed, "Workspace SSH service is unavailable")
			continue
		}
		check, cancel = context.WithTimeout(lifetime, 5*time.Second)
		current, err = g.Service.AuthorizeSSH(check, id, grant.Fingerprint)
		cancel()
		if err != nil || current != grant {
			_ = upstream.Close()
			_ = channel.Reject(ssh.Prohibited, "Workspace access expired")
			return
		}
		stream, requests, err := channel.Accept()
		if err != nil {
			upstream.Close()
			return
		}
		defer upstream.Close()
		defer stream.Close()
		go ssh.DiscardRequests(requests)
		go func() { <-lifetime.Done(); _ = upstream.Close() }()
		go func() {
			_, _ = io.Copy(upstream, stream)
			if half, ok := upstream.(interface{ CloseWrite() error }); ok {
				_ = half.CloseWrite()
			} else {
				_ = upstream.Close()
			}
		}()
		_, _ = io.Copy(stream, upstream)
		return
	}
}
