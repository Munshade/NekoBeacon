package bridge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"nekobeacon/daemon/internal/protocol"
)

const (
	MaxPipeFrameBytes   = 16384
	maxPipeClients      = 8
	pipeReadIdleTimeout = 5 * time.Minute
	pipeWriteTimeout    = 5 * time.Second
)

func PipeNameForCurrentUser() (pipeName string, sddl string, err error) {
	token := windows.GetCurrentProcessToken()
	tu, err := token.GetTokenUser()
	if err != nil {
		return "", "", fmt.Errorf("get token user: %w", err)
	}
	sid := tu.User.Sid.String()
	return `\\.\pipe\nekobeacon-` + sid, fmt.Sprintf("D:P(A;;GA;;;%s)", sid), nil
}

func WriteFrame(w io.Writer, payload []byte) error {
	if len(payload) == 0 || len(payload) > MaxPipeFrameBytes {
		return fmt.Errorf("invalid frame length: %d", len(payload))
	}
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func ReadFrame(r io.Reader) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(lenBuf[:])
	if n == 0 || n > MaxPipeFrameBytes {
		return nil, fmt.Errorf("frame size out of bounds: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

type Server struct {
	pipeName     string
	sddl         string
	onClient     func(clientID uint64, state protocol.TrackState)
	onDisconnect func(clientID uint64)

	mu       sync.Mutex
	listener net.Listener
	sem      chan struct{}
	nextID   atomic.Uint64
}

func NewServer(pipeName, sddl string, onTrack func(protocol.TrackState)) *Server {
	var wrapped func(uint64, protocol.TrackState)
	if onTrack != nil {
		wrapped = func(_ uint64, state protocol.TrackState) {
			onTrack(state)
		}
	}
	return NewMultiServer(pipeName, sddl, wrapped, nil)
}

func NewMultiServer(
	pipeName, sddl string,
	onClient func(clientID uint64, state protocol.TrackState),
	onDisconnect func(clientID uint64),
) *Server {
	return &Server{
		pipeName:     pipeName,
		sddl:         sddl,
		onClient:     onClient,
		onDisconnect: onDisconnect,
		sem:          make(chan struct{}, maxPipeClients),
	}
}

func (s *Server) Start(ctx context.Context) error {
	ln, err := winio.ListenPipe(s.pipeName, &winio.PipeConfig{
		SecurityDescriptor: s.sddl,
		InputBufferSize:    MaxPipeFrameBytes,
		OutputBufferSize:   4096,
	})
	if err != nil {
		return fmt.Errorf("listen pipe %s: %w", s.pipeName, err)
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, winio.ErrPipeListenerClosed) {
					return
				}
				time.Sleep(100 * time.Millisecond)
				continue
			}
			select {
			case s.sem <- struct{}{}:
				clientID := s.nextID.Add(1)
				go func() {
					defer func() { <-s.sem }()
					s.handleConn(clientID, conn)
				}()
			default:
				_ = conn.Close()
			}
		}
	}()

	return nil
}

func (s *Server) handleConn(clientID uint64, conn net.Conn) {
	defer func() {
		_ = conn.Close()
		if s.onDisconnect != nil {
			s.onDisconnect(clientID)
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(pipeReadIdleTimeout))
		raw, err := ReadFrame(conn)
		if err != nil {
			return
		}
		var state protocol.TrackState
		if err := json.Unmarshal(raw, &state); err != nil {
			_ = conn.SetWriteDeadline(time.Now().Add(pipeWriteTimeout))
			_ = WriteFrame(conn, []byte(`{"ok":false,"error":"invalid json"}`))
			continue
		}
		state = protocol.SanitizeTrackState(state)
		state.Source = protocol.SourceDesktop
		if s.onClient != nil {
			s.onClient(clientID, state)
		}
		_ = conn.SetWriteDeadline(time.Now().Add(pipeWriteTimeout))
		if err := WriteFrame(conn, []byte(`{"ok":true}`)); err != nil {
			return
		}
	}
}
