package core

import (
	"bytes"
	"crypto/subtle"
	"math/big"
	"testing"
)

func TestSpake2GroupProperties(t *testing.T) {
	for name, elem := range map[string]*big.Int{"g": spake2G, "M": spake2M, "N": spake2N} {
		if elem.Cmp(spake2One) <= 0 || elem.Cmp(spake2P) >= 0 {
			t.Fatalf("%s out of range", name)
		}
		if new(big.Int).Exp(elem, spake2Q, spake2P).Cmp(spake2One) != 0 {
			t.Fatalf("%s is not in order-q subgroup", name)
		}
	}
	if spake2M.Cmp(spake2N) == 0 || spake2M.Cmp(spake2G) == 0 || spake2N.Cmp(spake2G) == 0 {
		t.Fatal("generators must be distinct")
	}
}

func TestSpake2RoundTrip(t *testing.T) {
	exporter := bytes.Repeat([]byte{0x42}, 32)
	code := "482913"

	client, err := newSpake2Client(exporter, code)
	if err != nil {
		t.Fatal(err)
	}
	pB, cB, expectedCA, err := spake2ServerStep(exporter, code, client.pA[:])
	if err != nil {
		t.Fatal(err)
	}
	cA, err := client.finish(pB[:], cB[:])
	if err != nil {
		t.Fatalf("client.finish failed: %v", err)
	}
	if subtle.ConstantTimeCompare(cA[:], expectedCA[:]) != 1 {
		t.Fatal("client confirmation mismatch")
	}
}

func TestSpake2WrongCodeRejected(t *testing.T) {
	exporter := bytes.Repeat([]byte{0x11}, 32)
	client, err := newSpake2Client(exporter, "123456")
	if err != nil {
		t.Fatal(err)
	}
	pB, cB, _, err := spake2ServerStep(exporter, "654321", client.pA[:])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.finish(pB[:], cB[:]); err == nil {
		t.Fatal("expected mismatch for wrong pickup code")
	}
}

func TestSpake2MITMExporterMismatchRejected(t *testing.T) {
	exporterClient := bytes.Repeat([]byte{0xaa}, 32)
	exporterServer := bytes.Repeat([]byte{0xbb}, 32)
	code := "007912"

	client, err := newSpake2Client(exporterClient, code)
	if err != nil {
		t.Fatal(err)
	}
	pB, cB, _, err := spake2ServerStep(exporterServer, code, client.pA[:])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.finish(pB[:], cB[:]); err == nil {
		t.Fatal("expected MITM rejection when TLS exporters differ")
	}
}

func TestSpake2InvalidSubgroupElementsRejected(t *testing.T) {
	exporter := bytes.Repeat([]byte{0x22}, 32)
	for _, bad := range []*big.Int{
		big.NewInt(0),
		big.NewInt(1),
		new(big.Int).Sub(spake2P, big.NewInt(1)),
		new(big.Int).Set(spake2P),
	} {
		var raw [spake2ElementSize]byte
		if bad.Cmp(spake2P) <= 0 {
			bad.FillBytes(raw[:])
		}
		if _, _, _, err := spake2ServerStep(exporter, "123456", raw[:]); err == nil {
			t.Fatalf("expected error for invalid element %v", bad)
		}
	}
}
