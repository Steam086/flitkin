package core

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"math/big"
)

const (
	oneShotQRALPN     = "flitkin-oneshot-qr/1"
	oneShotCodeALPN   = "flitkin-oneshot-code/1"
	oneShotExporter   = "EXPORTER-FlitKin-oneshot-v1"
	spake2ElementSize = 256
)

var (
	// RFC 3526 group 14.
	spake2P = mustHexBigInt(
		"FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
			"29024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
			"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245" +
			"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
			"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3D" +
			"C2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F" +
			"83655D23DCA3AD961C62F356208552BB9ED529077096966D" +
			"670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B" +
			"E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9" +
			"DE2BCBF6955817183995497CEA956AE515D2261898FA0510" +
			"15728E5A8AACAA68FFFFFFFFFFFFFFFF",
	)
	spake2One = big.NewInt(1)
	spake2G   = big.NewInt(2)
	spake2Q   = new(big.Int).Rsh(new(big.Int).Sub(spake2P, spake2One), 1)
	spake2QM1 = new(big.Int).Sub(spake2Q, spake2One)
	spake2M   = spake2HashToSubgroup("FlitKin-SPAKE2-v1-M")
	spake2N   = spake2HashToSubgroup("FlitKin-SPAKE2-v1-N")
)

func mustHexBigInt(s string) *big.Int {
	v, ok := new(big.Int).SetString(s, 16)
	if !ok {
		panic("invalid hex big int")
	}
	return v
}

func spake2HashToSubgroup(label string) *big.Int {
	var buf [spake2ElementSize]byte
	for i := uint32(0); i < 8; i++ {
		h := sha256.New()
		h.Write([]byte(label))
		var counter [4]byte
		binary.BigEndian.PutUint32(counter[:], i)
		h.Write(counter[:])
		copy(buf[i*32:(i+1)*32], h.Sum(nil))
	}
	u := new(big.Int).SetBytes(buf[:])
	u.Mod(u, spake2P)
	u.Mul(u, u)
	u.Mod(u, spake2P)
	return u
}

func spake2DeriveW(exporter []byte, code string) (*big.Int, [32]byte) {
	h := sha256.New()
	h.Write([]byte("FlitKin-SPAKE2-v1-w|"))
	h.Write(exporter)
	h.Write([]byte(code))
	var raw [32]byte
	h.Sum(raw[:0])
	w := new(big.Int).SetBytes(raw[:])
	w.Mod(w, spake2QM1)
	w.Add(w, spake2One)
	return w, raw
}

func spake2Encode(v *big.Int) [spake2ElementSize]byte {
	var out [spake2ElementSize]byte
	v.FillBytes(out[:])
	return out
}

func spake2ValidateElement(raw []byte) (*big.Int, error) {
	if len(raw) != spake2ElementSize {
		return nil, errors.New("invalid spake2 element length")
	}
	x := new(big.Int).SetBytes(raw)
	if x.Cmp(spake2One) <= 0 || x.Cmp(spake2P) >= 0 {
		return nil, errors.New("spake2 element out of range")
	}
	if new(big.Int).Exp(x, spake2Q, spake2P).Cmp(spake2One) != 0 {
		return nil, errors.New("spake2 element not in subgroup")
	}
	return x, nil
}

func spake2RandomScalar() (*big.Int, error) {
	n, err := rand.Int(rand.Reader, spake2QM1)
	if err != nil {
		return nil, err
	}
	return n.Add(n, spake2One), nil
}

func spake2Transcript(exporter []byte, pA, pB, k [spake2ElementSize]byte, wRaw [32]byte) (cA, cB [32]byte) {
	h := sha256.New()
	h.Write([]byte("FlitKin-SPAKE2-v1-TT|"))
	h.Write(exporter)
	h.Write(pA[:])
	h.Write(pB[:])
	h.Write(k[:])
	h.Write(wRaw[:])
	tt := h.Sum(nil)

	macA := hmac.New(sha256.New, tt)
	macA.Write([]byte("client-confirm"))
	macA.Sum(cA[:0])

	macB := hmac.New(sha256.New, tt)
	macB.Write([]byte("server-confirm"))
	macB.Sum(cB[:0])
	return cA, cB
}

type spake2Client struct {
	exporter []byte
	x        *big.Int
	w        *big.Int
	wRaw     [32]byte
	pA       [spake2ElementSize]byte
}

func newSpake2Client(exporter []byte, code string) (*spake2Client, error) {
	x, err := spake2RandomScalar()
	if err != nil {
		return nil, err
	}
	return newSpake2ClientWithScalar(exporter, code, x), nil
}

func newSpake2ClientWithScalar(exporter []byte, code string, x *big.Int) *spake2Client {
	w, wRaw := spake2DeriveW(exporter, code)
	gx := new(big.Int).Exp(spake2G, x, spake2P)
	mw := new(big.Int).Exp(spake2M, w, spake2P)
	pA := new(big.Int).Mul(gx, mw)
	pA.Mod(pA, spake2P)
	return &spake2Client{
		exporter: append([]byte(nil), exporter...),
		x:        new(big.Int).Set(x),
		w:        w,
		wRaw:     wRaw,
		pA:       spake2Encode(pA),
	}
}

func (c *spake2Client) finish(pBRaw, cBRaw []byte) ([32]byte, error) {
	var empty [32]byte
	pB, err := spake2ValidateElement(pBRaw)
	if err != nil {
		return empty, err
	}
	if len(cBRaw) != 32 {
		return empty, errors.New("invalid server confirm length")
	}
	qMinusW := new(big.Int).Sub(spake2Q, c.w)
	invNw := new(big.Int).Exp(spake2N, qMinusW, spake2P)
	base := new(big.Int).Mul(pB, invNw)
	base.Mod(base, spake2P)
	k := new(big.Int).Exp(base, c.x, spake2P)

	var pBArr [spake2ElementSize]byte
	copy(pBArr[:], pBRaw)
	cA, expectedCB := spake2Transcript(c.exporter, c.pA, pBArr, spake2Encode(k), c.wRaw)
	if subtle.ConstantTimeCompare(expectedCB[:], cBRaw) != 1 {
		return empty, errors.New("spake2 server confirm mismatch")
	}
	return cA, nil
}

func spake2ServerStep(exporter []byte, code string, pARaw []byte) (pB [spake2ElementSize]byte, cB, expectedCA [32]byte, err error) {
	y, err := spake2RandomScalar()
	if err != nil {
		return pB, cB, expectedCA, err
	}
	return spake2ServerStepWithScalar(exporter, code, pARaw, y)
}

func spake2ServerStepWithScalar(exporter []byte, code string, pARaw []byte, y *big.Int) (pB [spake2ElementSize]byte, cB, expectedCA [32]byte, err error) {
	pA, err := spake2ValidateElement(pARaw)
	if err != nil {
		return pB, cB, expectedCA, err
	}
	w, wRaw := spake2DeriveW(exporter, code)
	gy := new(big.Int).Exp(spake2G, y, spake2P)
	nw := new(big.Int).Exp(spake2N, w, spake2P)
	pBInt := new(big.Int).Mul(gy, nw)
	pBInt.Mod(pBInt, spake2P)
	pB = spake2Encode(pBInt)

	qMinusW := new(big.Int).Sub(spake2Q, w)
	invMw := new(big.Int).Exp(spake2M, qMinusW, spake2P)
	base := new(big.Int).Mul(pA, invMw)
	base.Mod(base, spake2P)
	k := new(big.Int).Exp(base, y, spake2P)

	var pAArr [spake2ElementSize]byte
	copy(pAArr[:], pARaw)
	expectedCA, cB = spake2Transcript(exporter, pAArr, pB, spake2Encode(k), wRaw)
	return pB, cB, expectedCA, nil
}

func oneShotQRProof(exporter, token []byte) [32]byte {
	mac := hmac.New(sha256.New, exporter)
	mac.Write([]byte("qr|"))
	mac.Write(token)
	var out [32]byte
	mac.Sum(out[:0])
	return out
}
