package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestTelnetProtocol(t *testing.T) {
	ours, theirs := net.Pipe()
	defer theirs.Close()
	s := newTelnet(ours, 300, 40)
	got := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(s)
		got <- b
	}()
	theirs.SetDeadline(time.Now().Add(5 * time.Second))
	exchange := func(send, want []byte) {
		t.Helper()
		go theirs.Write(send)
		if len(want) == 0 {
			return
		}
		b := make([]byte, len(want))
		if _, err := io.ReadFull(theirs, b); err != nil || !bytes.Equal(b, want) {
			t.Fatalf("на %v ответили %v (%v), нужно %v", send, b, err, want)
		}
	}
	exchange([]byte{iac, will, optEcho}, []byte{iac, do, optEcho})
	exchange([]byte{iac, do, optTType}, []byte{iac, will, optTType})
	exchange([]byte{iac, sb, optTType, 1, iac, se}, []byte("\xff\xfa\x18\x00XTERM\xff\xf0"))
	exchange([]byte{iac, do, optNAWS}, []byte{iac, will, optNAWS})
	// 300 = 1·256+44, а байт 255 внутри размера удваивается
	size := make([]byte, 9)
	if io.ReadFull(theirs, size); !bytes.Equal(size, []byte{iac, sb, optNAWS, 1, 44, 0, 40, iac, se}) {
		t.Fatalf("размер: %v", size)
	}
	go s.Resize(255, 24)
	size = make([]byte, 10)
	if io.ReadFull(theirs, size); !bytes.Equal(size, []byte{iac, sb, optNAWS, 0, iac, iac, 0, 24, iac, se}) {
		t.Fatalf("новый размер: %v", size)
	}
	exchange([]byte{iac, do, 32}, []byte{iac, wont, 32})
	exchange([]byte{iac, will, 5}, []byte{iac, dont, 5})
	go s.Write([]byte("a\r\xff"))
	if b := make([]byte, 5); true {
		if io.ReadFull(theirs, b); string(b) != "a\r\x00\xff\xff" {
			t.Fatalf("ввод: %q", b)
		}
	}
	// повтор не требует ответа, данные рвутся где угодно, CR NUL — это CR
	for _, p := range []string{"lo\xff", "\xfb\x01gin\r\x00\r\n", "\xff\xff", "\xff\xf1ok"} {
		theirs.Write([]byte(p))
	}
	theirs.Close()
	if b := <-got; string(b) != "login\r\r\n\xffok" {
		t.Errorf("вывод: %q", b)
	}
}

func TestDialErrors(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	if _, err := DialTelnet(context.Background(), addr, 80, 24); err == nil || !strings.Contains(err.Error(), "Порт закрыт") {
		t.Error(err)
	}
	// на порту не SSH, и человек закрыл вкладку, пока ждали
	l, _ = net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := DialSSH(ctx, l.Addr().String(), SSHOptions{User: "a"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
}
