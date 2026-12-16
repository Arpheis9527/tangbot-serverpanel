package main

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

func TestExportAddSeatEntries(t *testing.T) {
	// crypto.FromECDSA returns bytes; build the 64-char hex string directly.
	masterKey, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	memberKey, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	masterSeed := common.Bytes2Hex(crypto.FromECDSA(masterKey))
	memberSeed := common.Bytes2Hex(crypto.FromECDSA(memberKey))
	memberAddr := crypto.PubkeyToAddress(memberKey.PublicKey)

	const sourcePassword = "source-pass-123"
	const targetPassword = "target-pass-456"
	root := t.TempDir()
	sourcePath := groupVaultPath(root, "source")
	source := NewKeystore(sourcePath, 0)
	if err := source.Load(); err != nil {
		t.Fatal(err)
	}
	if err := source.AddSeat(sourcePassword, "master", "主号", masterSeed, ""); err != nil {
		t.Fatal(err)
	}
	if err := source.AddSeat(sourcePassword, "member", "队员", memberSeed, ""); err != nil {
		t.Fatal(err)
	}

	entries, err := source.ExportSeatEntries(sourcePassword, []common.Address{memberAddr})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("exported %d entries, want 1", len(entries))
	}
	if _, err := source.ExportSeatEntries("wrong-password", []common.Address{memberAddr}); err == nil {
		t.Fatal("export with wrong password should fail")
	}
	if _, err := source.ExportSeatEntries(sourcePassword, nil); err == nil {
		t.Fatal("export with no addresses should fail")
	}

	targetPath := groupVaultPath(root, "target")
	target := NewKeystore(targetPath, 0)
	if err := target.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := target.AddSeatEntries("short", entries); err == nil {
		t.Fatal("short target password should fail")
	}
	added, err := target.AddSeatEntries(targetPassword, entries)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if len(added) != 1 || added[0] != memberAddr.Hex() {
		t.Fatalf("added=%v want %s", added, memberAddr.Hex())
	}

	check := NewKeystore(targetPath, 0)
	if err := check.Load(); err != nil {
		t.Fatal(err)
	}
	if err := check.Unlock(targetPassword); err != nil {
		t.Fatalf("unlock target: %v", err)
	}
	seats := check.Seats()
	if len(seats) != 1 || seats[0].Address != memberAddr || seats[0].Kind != "member" {
		t.Fatalf("target seats = %+v", seats)
	}

	duplicate := NewKeystore(targetPath, 0)
	if err := duplicate.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := duplicate.AddSeatEntries(targetPassword, entries); err == nil {
		t.Fatal("adding the same seat twice should fail")
	}

	removed, err := source.RemoveSeats(sourcePassword, []common.Address{memberAddr})
	if err != nil || removed != 1 {
		t.Fatalf("remove: removed=%d err=%v", removed, err)
	}
	if err := source.Unlock(sourcePassword); err != nil {
		t.Fatal(err)
	}
	remain := source.Seats()
	if len(remain) != 1 || remain[0].Kind != "master" {
		t.Fatalf("source should keep only master: %+v", remain)
	}
}
