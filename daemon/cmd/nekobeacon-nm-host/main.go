package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/Microsoft/go-winio"

	"nekobeacon/daemon/internal/bridge"
)

const (
	maxNativeMessageBytes = 16384
	pipeDialTimeout       = 500 * time.Millisecond
	pipeIOTimeout         = 5 * time.Second
)

func readNativeMessage(r io.Reader) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(lenBuf[:])
	if n == 0 || n > maxNativeMessageBytes {
		return nil, fmt.Errorf("message length out of range: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeNativeMessage(w io.Writer, payload []byte) error {
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func writeErrorResp(msg string) {
	raw, _ := json.Marshal(map[string]any{
		"ok":    false,
		"error": msg,
	})
	_ = writeNativeMessage(os.Stdout, raw)
}

func exchangePipe(pipeName string, pipeConn *net.Conn, msg []byte) ([]byte, string) {
	reused := *pipeConn != nil
	for attempt := 0; attempt < 2; attempt++ {
		if *pipeConn == nil {
			timeout := pipeDialTimeout
			conn, dialErr := winio.DialPipe(pipeName, &timeout)
			if dialErr != nil {
				if attempt == 0 && !reused {
					return nil, "daemon not running"
				}
				return nil, "daemon disconnected"
			}
			*pipeConn = conn
		}

		_ = (*pipeConn).SetWriteDeadline(time.Now().Add(pipeIOTimeout))
		if err := bridge.WriteFrame(*pipeConn, msg); err != nil {
			_ = (*pipeConn).Close()
			*pipeConn = nil
			if reused && attempt == 0 {
				reused = false
				continue
			}
			return nil, "pipe write failed"
		}

		_ = (*pipeConn).SetReadDeadline(time.Now().Add(pipeIOTimeout))
		ack, err := bridge.ReadFrame(*pipeConn)
		if err != nil {
			_ = (*pipeConn).Close()
			*pipeConn = nil
			if reused && attempt == 0 {
				reused = false
				continue
			}
			return nil, "pipe read failed"
		}
		_ = (*pipeConn).SetDeadline(time.Time{})
		return ack, ""
	}
	return nil, "daemon disconnected"
}

func main() {
	pipeName, _, err := bridge.PipeNameForCurrentUser()
	if err != nil {
		writeErrorResp("failed to resolve local pipe")
		os.Exit(1)
	}

	var pipeConn net.Conn
	defer func() {
		if pipeConn != nil {
			_ = pipeConn.Close()
		}
	}()

	for {
		msg, err := readNativeMessage(os.Stdin)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return
			}
			writeErrorResp("invalid native message")
			return
		}

		ack, errMsg := exchangePipe(pipeName, &pipeConn, msg)
		if errMsg != "" {
			writeErrorResp(errMsg)
			continue
		}

		if err := writeNativeMessage(os.Stdout, ack); err != nil {
			return
		}
	}
}
