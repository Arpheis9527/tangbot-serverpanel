package main

import "testing"

// 用公开的测试助记词核对派生路径，确保 m/44'/60'/0'/0/i 出的是标准地址。
func TestDeriveKnownVectors(t *testing.T) {
	const mnemonic = "test test test test test test test test test test test junk"
	cases := map[string]string{
		"m/44'/60'/0'/0/0": "0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266",
		"m/44'/60'/0'/0/1": "0x70997970C51812dc3A010C7d01b50e0d17dc79C8",
		"m/44'/60'/0'/0/2": "0x3C44CdDdB6a900fa2b585dd299e03d12FA4293BC",
	}
	for path, want := range cases {
		key, addr, err := derive(mnemonic, path)
		wipeKey(key)
		if err != nil {
			t.Fatalf("派生 %s 失败：%v", path, err)
		}
		if addr.Hex() != want {
			t.Fatalf("%s 地址不对：got %s want %s", path, addr.Hex(), want)
		}
	}
}

func TestDeriveRejectsBadMnemonic(t *testing.T) {
	key, _, err := derive("test test test test test test test test test test test", "m/44'/60'/0'/0/0")
	wipeKey(key)
	if err == nil {
		t.Fatal("11 个单词应当校验不过")
	}
}

func TestValidateDerivation(t *testing.T) {
	if err := validateDerivation(0, 1); err != nil {
		t.Fatalf("正常参数被拒：%v", err)
	}
	if err := validateDerivation(0, 0); err == nil {
		t.Fatal("数量 0 应当被拒")
	}
	if err := validateDerivation(0, 501); err == nil {
		t.Fatal("数量 501 应当被拒")
	}
	if err := validateDerivation(-1, 1); err == nil {
		t.Fatal("负起始序号应当被拒")
	}
}
