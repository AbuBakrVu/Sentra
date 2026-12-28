// Package remote подключается к устройству по SSH или Telnet и отдаёт его
// консоль как поток байтов.
package remote

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const dialTimeout = 10 * time.Second

// Session — открытая консоль устройства.
type Session interface {
	io.ReadWriteCloser
	Resize(cols, rows int)
}

// HostKey — ключ, которым устройство подтверждает, что это оно.
type HostKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
}

// SSHOptions — как войти. Verify решает, доверять ли ключу устройства, Ask
// передаёт человеку дополнительные вопросы, например код из приложения.
type SSHOptions struct {
	User, Password string
	Cols, Rows     int
	Known          *HostKey
	Verify         func(HostKey) error
	Ask            func(question string, echo bool) (string, error)
}

// ErrAuth — устройство не приняло логин или пароль.
var ErrAuth = errors.New("Устройство не приняло логин или пароль")

type sshSession struct {
	client *ssh.Client
	sess   *ssh.Session
	in     io.WriteCloser
	out    io.Reader
}

// старое сетевое оборудование не знает современных алгоритмов. Они идут
// первыми, а слабые остаются на случай, когда иначе не договориться.
func algorithms(cfg *ssh.ClientConfig, known *HostKey) {
	good, old := ssh.SupportedAlgorithms(), ssh.InsecureAlgorithms()
	cfg.KeyExchanges = slices.Concat(good.KeyExchanges, old.KeyExchanges)
	cfg.Ciphers = slices.Concat(good.Ciphers, old.Ciphers)
	cfg.MACs = slices.Concat(good.MACs, old.MACs)
	cfg.HostKeyAlgorithms = slices.Concat(good.HostKeys, old.HostKeys)
	if known == nil {
		return
	}
	// просим ключ того же вида, что запомнили: у устройства их бывает несколько
	same := []string{known.Type}
	if known.Type == ssh.KeyAlgoRSA {
		same = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	cfg.HostKeyAlgorithms = append(same, slices.DeleteFunc(cfg.HostKeyAlgorithms, func(a string) bool { return slices.Contains(same, a) })...)
}

// DialSSH открывает консоль по SSH.
func DialSSH(ctx context.Context, addr string, o SSHOptions) (Session, error) {
	var refused error // человек или Sentra не доверились ключу
	used := false
	cfg := &ssh.ClientConfig{
		User: o.User,
		Auth: []ssh.AuthMethod{
			ssh.Password(o.Password),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
				out := make([]string, len(questions))
				for i, q := range questions {
					if !echos[i] && !used {
						used = true
						out[i] = o.Password
						continue
					}
					a, err := o.Ask(q, echos[i])
					if err != nil {
						return nil, err
					}
					out[i] = a
				}
				return out, nil
			}),
		},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			refused = o.Verify(HostKey{Type: key.Type(), Fingerprint: ssh.FingerprintSHA256(key)})
			return refused
		},
	}
	algorithms(cfg, o.Known)

	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, dialError(err)
	}
	// рукопожатие ждёт ответов человека, поэтому обрываем его вместе с ctx
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		stop()
		conn.Close()
		switch msg := err.Error(); {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case refused != nil:
			return nil, refused
		case strings.Contains(msg, "unable to authenticate"):
			return nil, ErrAuth
		case strings.Contains(msg, "no common algorithm"):
			return nil, errors.New("Не удалось договориться о шифровании: устройство слишком старое или слишком строго настроено")
		default:
			return nil, errors.New("Соединение по SSH не установилось. Проверьте, что на этом порту работает SSH")
		}
	}
	client := ssh.NewClient(c, chans, reqs)
	s, err := openShell(client, o)
	if !stop() || err != nil {
		client.Close()
		if err == nil {
			err = ctx.Err()
		}
		return nil, err
	}
	return s, nil
}

func openShell(client *ssh.Client, o SSHOptions) (*sshSession, error) {
	fail := errors.New("Вход выполнен, но устройство не открыло консоль")
	sess, err := client.NewSession()
	if err != nil {
		return nil, fail
	}
	s := &sshSession{client: client, sess: sess}
	if s.in, err = sess.StdinPipe(); err != nil {
		return nil, fail
	}
	if s.out, err = sess.StdoutPipe(); err != nil {
		return nil, fail
	}
	if err = sess.RequestPty("xterm-256color", o.Rows, o.Cols, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return nil, fail
	}
	if err = sess.Shell(); err != nil {
		return nil, fail
	}
	return s, nil
}

func (s *sshSession) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *sshSession) Write(p []byte) (int, error) { return s.in.Write(p) }
func (s *sshSession) Resize(cols, rows int)       { s.sess.WindowChange(rows, cols) }
func (s *sshSession) Close() error                { s.sess.Close(); return s.client.Close() }

func dialError(err error) error {
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &ne) && ne.Timeout():
		return errors.New("Устройство не ответило за 10 секунд. Проверьте, что оно включено и порт не закрыт межсетевым экраном")
	case strings.Contains(err.Error(), "refused"):
		return errors.New("Порт закрыт: эта служба на устройстве выключена или работает на другом порту")
	default:
		return errors.New("До устройства нет связи с сервера Sentra")
	}
}
