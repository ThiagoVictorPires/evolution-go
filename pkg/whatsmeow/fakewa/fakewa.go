// Package fakewa é um servidor do WhatsApp de mentira, só para testes: faz o
// aperto de mão (Noise XX), aceita o login de aparelhos pareados e permite
// simular queda, servidor fora do ar, silêncio e aparelho removido.
package fakewa

import (
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"go.mau.fi/libsignal/ecc"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waCert"
	"go.mau.fi/whatsmeow/proto/waWa6"
	"go.mau.fi/whatsmeow/socket"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/util/gcmutil"
	"go.mau.fi/whatsmeow/util/keys"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"
	"google.golang.org/protobuf/proto"
)

type Server struct {
	http   *httptest.Server
	static *keys.KeyPair
	cert   []byte

	mu        sync.Mutex
	alive     map[uint64]*session // por número, como no WhatsApp: um por aparelho
	logins    int
	conflicts int
	dials     int
	removed   int
	down      bool
	mute      bool
	dropFast  bool
}

type session struct {
	conn  *websocket.Conn
	write cipher.AEAD
	mu    sync.Mutex
	count uint32
}

// New sobe o servidor e faz a whatsmeow confiar no certificado dele até o fim do teste.
func New(t testing.TB) *Server {
	root, inter, static := keys.NewKeyPair(), keys.NewKeyPair(), keys.NewKeyPair()
	original := whatsmeow.WACertPubKey
	whatsmeow.WACertPubKey = *root.Pub

	details := func(serial, issuer uint32, key []byte) []byte {
		raw, err := proto.Marshal(&waCert.CertChain_NoiseCertificate_Details{
			Serial: proto.Uint32(serial), IssuerSerial: proto.Uint32(issuer), Key: key,
			NotBefore: proto.Uint64(uint64(time.Now().Add(-time.Hour).Unix())),
			NotAfter:  proto.Uint64(uint64(time.Now().Add(time.Hour).Unix())),
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	signed := func(by *keys.KeyPair, raw []byte) *waCert.CertChain_NoiseCertificate {
		sig := ecc.CalculateSignature(ecc.NewDjbECPrivateKey(*by.Priv), raw)
		return &waCert.CertChain_NoiseCertificate{Details: raw, Signature: sig[:]}
	}
	cert, err := proto.Marshal(&waCert.CertChain{
		Intermediate: signed(root, details(1, whatsmeow.WACertIssuerSerial, inter.Pub[:])),
		Leaf:         signed(inter, details(2, 1, static.Pub[:])),
	})
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{static: static, cert: cert, alive: map[uint64]*session{}}
	s.http = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(func() {
		s.Drop()
		s.http.CloseClientConnections()
		whatsmeow.WACertPubKey = original
	})
	return s
}

// Connect aponta o cliente da whatsmeow para este servidor.
func (s *Server) Connect(cli *whatsmeow.Client) {
	h := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		s.mu.Lock()
		s.dials++
		down := s.down
		s.mu.Unlock()
		if down {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("rede fora do ar")}
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = "http", strings.TrimPrefix(s.http.URL, "http://")
		return http.DefaultTransport.RoundTrip(r)
	})}
	cli.SetWebsocketHTTPClient(h)
	cli.SetPreLoginHTTPClient(h)
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Pair preenche o aparelho como se já tivesse lido o QR.
func Pair(device *store.Device, number string, deviceID uint16) types.JID {
	jid := types.JID{User: number, Device: deviceID, Server: types.DefaultUserServer}
	device.ID = &jid
	device.PushName = "Barbearia de teste"
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details: []byte{1}, AccountSignature: make([]byte, 64),
		AccountSignatureKey: make([]byte, 32), DeviceSignature: make([]byte, 64),
	}
	return jid
}

func (s *Server) set(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

func (s *Server) SetDown(v bool)     { s.set(func() { s.down = v }) }     // rede fora do ar
func (s *Server) SetMute(v bool)     { s.set(func() { s.mute = v }) }     // aceita, mas não responde
func (s *Server) SetDropFast(v bool) { s.set(func() { s.dropFast = v }) } // derruba logo após o login

func (s *Server) Logins() (n int)    { s.set(func() { n = s.logins }); return }
func (s *Server) Conflicts() (n int) { s.set(func() { n = s.conflicts }); return }
func (s *Server) Removed() (n int)   { s.set(func() { n = s.removed }); return } // pedidos de "remover aparelho"
func (s *Server) Dials() (n int)     { s.set(func() { n = s.dials }); return }
func (s *Server) Alive() (n int)     { s.set(func() { n = len(s.alive) }); return }

func (s *Server) sessions() (all []*session) {
	s.set(func() {
		for _, ss := range s.alive {
			all = append(all, ss)
		}
	})
	return
}

// Drop fecha as conexões sem aviso, como o servidor do WhatsApp faz de tempos em tempos.
func (s *Server) Drop() {
	for _, ss := range s.sessions() {
		ss.conn.CloseNow()
	}
}

// StreamError avisa todos os aparelhos e fecha, como em "conectado em outro lugar" (replaced) ou removido (device_removed).
func (s *Server) StreamError(code, conflict string) {
	s.StreamErrorAfter(code, conflict, 50*time.Millisecond)
}

// StreamErrorAfter escolhe quanto tempo separa o aviso do fechamento.
func (s *Server) StreamErrorAfter(code, conflict string, wait time.Duration) {
	for _, ss := range s.sessions() {
		ss.streamError(code, conflict, wait)
	}
}

// Notify manda um aviso do servidor (por exemplo "mex") a todos os aparelhos.
func (s *Server) Notify(kind string, content ...waBinary.Node) {
	for _, ss := range s.sessions() {
		ss.send(waBinary.Node{Tag: "notification", Attrs: waBinary.Attrs{
			"type": kind, "from": types.ServerJID, "id": "aviso-1", "t": time.Now().Unix(),
		}, Content: content})
	}
}

func (ss *session) streamError(code, conflict string, wait time.Duration) {
	attrs := waBinary.Attrs{}
	if code != "" {
		attrs["code"] = code
	}
	ss.send(waBinary.Node{Tag: "stream:error", Attrs: attrs, Content: []waBinary.Node{{
		Tag: "conflict", Attrs: waBinary.Attrs{"type": conflict},
	}}})
	time.Sleep(wait)
	// Fechamento educado: garante que o aviso chegou antes do fim da conexão.
	_ = ss.conn.Close(websocket.StatusNormalClosure, "")
}

func (ss *session) send(n waBinary.Node) {
	raw, err := waBinary.Marshal(n)
	if err != nil {
		return
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ct := ss.write.Seal(nil, iv(ss.count), raw, nil)
	ss.count++
	_ = ss.conn.Write(context.Background(), websocket.MessageBinary, frame(ct))
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(socket.FrameMaxSize)
	rd := &reader{conn: conn}

	read, write, payload, err := s.handshake(rd, conn)
	if err != nil {
		return
	}
	ss := &session{conn: conn, write: write}
	if payload.Username == nil {
		ss.send(waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"id": "qr", "type": "set", "xmlns": "md", "from": types.ServerJID},
			Content: []waBinary.Node{{Tag: "pair-device", Content: []waBinary.Node{
				{Tag: "ref", Content: []byte("ref-1")}, {Tag: "ref", Content: []byte("ref-2")},
			}}}})
	} else {
		s.mu.Lock()
		old := s.alive[*payload.Username]
		s.alive[*payload.Username] = ss
		s.logins++
		if old != nil {
			s.conflicts++
		}
		dropFast := s.dropFast
		s.mu.Unlock()
		defer s.set(func() {
			if s.alive[*payload.Username] == ss {
				delete(s.alive, *payload.Username)
			}
		})
		if old != nil {
			go old.streamError("", "replaced", 50*time.Millisecond)
		}
		ss.send(waBinary.Node{Tag: "success", Attrs: waBinary.Attrs{"t": time.Now().Unix()}})
		if dropFast {
			time.Sleep(100 * time.Millisecond)
			return
		}
	}

	for n := uint32(0); ; n++ {
		ct, err := rd.next()
		if err != nil {
			return
		}
		plain, err := read.Open(nil, iv(n), ct, nil)
		if err != nil {
			return
		}
		raw, err := waBinary.Unpack(plain)
		if err != nil {
			continue
		}
		node, err := waBinary.Unmarshal(raw)
		if err != nil || node.Tag != "iq" || node.Attrs["type"] == "result" {
			continue
		}
		var mute bool
		s.set(func() { mute = s.mute })
		if mute {
			continue
		}
		if len(node.GetChildrenByTag("remove-companion-device")) > 0 {
			s.set(func() { s.removed++ })
		}
		reply := waBinary.Node{Tag: "iq", Attrs: waBinary.Attrs{"id": node.Attrs["id"], "type": "result", "from": types.ServerJID}}
		if node.Attrs["xmlns"] == "encrypt" && node.Attrs["type"] == "get" {
			reply.Content = []waBinary.Node{{Tag: "count", Attrs: waBinary.Attrs{"value": "100"}}}
		}
		ss.send(reply)
	}
}

// handshake é o lado do servidor do Noise_XX_25519_AESGCM_SHA256.
func (s *Server) handshake(rd *reader, conn *websocket.Conn) (read, write cipher.AEAD, payload *waWa6.ClientPayload, err error) {
	header := make([]byte, len(socket.WAConnHeader))
	if err = rd.full(header); err != nil {
		return
	}
	raw, err := rd.next()
	if err != nil {
		return
	}
	var hello waWa6.HandshakeMessage
	if err = proto.Unmarshal(raw, &hello); err != nil {
		return
	}
	clientEph := [32]byte(hello.GetClientHello().GetEphemeral())
	eph := keys.NewKeyPair()

	nh := socket.NewNoiseHandshake()
	salt := []byte(socket.NoiseStartPattern)
	mix := func(priv, pub [32]byte) {
		secret, _ := curve25519.X25519(priv[:], pub[:])
		salt, _ = expand(salt, secret)
		_ = nh.MixIntoKey(secret)
	}
	nh.Start(socket.NoiseStartPattern, header)
	nh.Authenticate(clientEph[:])
	nh.Authenticate(eph.Pub[:])
	mix(*eph.Priv, clientEph)
	static := nh.Encrypt(s.static.Pub[:])
	mix(*s.static.Priv, clientEph)
	out, err := proto.Marshal(&waWa6.HandshakeMessage{ServerHello: &waWa6.HandshakeMessage_ServerHello{
		Ephemeral: eph.Pub[:], Static: static, Payload: nh.Encrypt(s.cert),
	}})
	if err != nil {
		return
	}
	if err = conn.Write(context.Background(), websocket.MessageBinary, frame(out)); err != nil {
		return
	}

	if raw, err = rd.next(); err != nil {
		return
	}
	var finish waWa6.HandshakeMessage
	if err = proto.Unmarshal(raw, &finish); err != nil {
		return
	}
	clientStatic, err := nh.Decrypt(finish.GetClientFinish().GetStatic())
	if err != nil {
		return
	}
	mix(*eph.Priv, [32]byte(clientStatic))
	plain, err := nh.Decrypt(finish.GetClientFinish().GetPayload())
	if err != nil {
		return
	}
	payload = &waWa6.ClientPayload{}
	if err = proto.Unmarshal(plain, payload); err != nil {
		return
	}
	clientWrite, clientRead := expand(salt, nil)
	if read, err = gcmutil.Prepare(clientWrite); err != nil {
		return
	}
	write, err = gcmutil.Prepare(clientRead)
	return
}

func expand(salt, data []byte) (a, b []byte) {
	h := hkdf.New(sha256.New, data, salt, nil)
	a, b = make([]byte, 32), make([]byte, 32)
	_, _ = io.ReadFull(h, a)
	_, _ = io.ReadFull(h, b)
	return
}

func iv(n uint32) []byte {
	out := make([]byte, 12)
	binary.BigEndian.PutUint32(out[8:], n)
	return out
}

func frame(data []byte) []byte {
	return append([]byte{byte(len(data) >> 16), byte(len(data) >> 8), byte(len(data))}, data...)
}

// reader junta as mensagens do websocket num fluxo de quadros (3 bytes de tamanho + dados).
type reader struct {
	conn *websocket.Conn
	buf  []byte
}

func (r *reader) full(p []byte) error {
	for len(r.buf) < len(p) {
		_, msg, err := r.conn.Read(context.Background())
		if err != nil {
			return err
		}
		r.buf = append(r.buf, msg...)
	}
	r.buf = r.buf[copy(p, r.buf):]
	return nil
}

func (r *reader) next() ([]byte, error) {
	size := make([]byte, 3)
	if err := r.full(size); err != nil {
		return nil, err
	}
	data := make([]byte, int(size[0])<<16|int(size[1])<<8|int(size[2]))
	return data, r.full(data)
}
