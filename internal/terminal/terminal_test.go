package terminal

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestVaultEncryptedKeysAndProfiles(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "ssh_vault.json")
	keyPath := filepath.Join(dir, ".ssh_vault.key")
	v := NewVault(vaultPath, keyPath)

	pair, err := GenerateEphemeralRSAKey()
	if err != nil {
		t.Fatalf("GenerateEphemeralRSAKey failed: %v", err)
	}
	if !strings.HasPrefix(pair.AuthorizedPub, "ssh-rsa ") {
		t.Fatalf("unexpected authorized pub key prefix: %q", pair.AuthorizedPub)
	}

	// 1. Save named key and verify file does not store plaintext private key.
	savedKey, err := v.SaveKey(SSHKeyInput{
		Name:       "ops-main",
		Remark:     "shared key",
		PrivateKey: pair.PrivatePEM,
	})
	if err != nil {
		t.Fatalf("SaveKey failed: %v", err)
	}
	if savedKey.Fingerprint == "" || savedKey.ID == "" {
		t.Fatalf("expected non-empty id and fingerprint: %+v", savedKey)
	}

	rawDisk, err := os.ReadFile(vaultPath)
	if err != nil {
		t.Fatalf("read vault file: %v", err)
	}
	if strings.Contains(string(rawDisk), "BEGIN RSA PRIVATE KEY") {
		t.Fatalf("vault file must not contain plaintext private key")
	}

	// 2. Resolve key decrypts back to original PEM.
	pk, pass, err := v.ResolveKey(savedKey.ID)
	if err != nil {
		t.Fatalf("ResolveKey failed: %v", err)
	}
	if strings.TrimSpace(pk) != strings.TrimSpace(pair.PrivatePEM) || pass != "" {
		t.Fatalf("decrypted key mismatch")
	}

	// 3. Save VM password profile -> verify ciphertext on disk and decrypted recovery.
	vmProf, err := v.SaveProfile(SSHProfileInput{
		Kind:         "vm",
		Provider:     "oci",
		Account:      "oci-tokyo",
		VM:           "ocid1.instance.test",
		Port:         2222,
		Username:     "ubuntu",
		IPPreference: "ipv6",
		AuthType:     "password",
		Password:     "SuperSecret!Pass#99",
	})
	if err != nil {
		t.Fatalf("SaveProfile vm failed: %v", err)
	}
	if !vmProf.HasPassword || vmProf.Port != 2222 {
		t.Fatalf("unexpected vm profile view: %+v", vmProf)
	}

	rawDisk, _ = os.ReadFile(vaultPath)
	if strings.Contains(string(rawDisk), "SuperSecret!Pass#99") {
		t.Fatalf("vault file must not contain plaintext password")
	}

	_, creds, err := v.ResolveProfileCredentials(vmProf.ID)
	if err != nil || creds.Password != "SuperSecret!Pass#99" {
		t.Fatalf("expected decrypted password, got creds=%+v err=%v", creds, err)
	}

	// 4. Save custom profile referencing named key, then delete key -> reference cleared.
	customProf, err := v.SaveProfile(SSHProfileInput{
		Kind:       "custom",
		Label:      "home-nas",
		Host:       "nas.example.com",
		Port:       22,
		Username:   "admin",
		AuthType:   "saved_key",
		SavedKeyID: savedKey.ID,
	})
	if err != nil {
		t.Fatalf("SaveProfile custom failed: %v", err)
	}
	if err := v.DeleteKey(savedKey.ID); err != nil {
		t.Fatalf("DeleteKey failed: %v", err)
	}
	reloaded, err := v.GetProfile(customProf.ID)
	if err != nil || reloaded == nil || reloaded.SavedKeyID != "" {
		t.Fatalf("expected saved_key_id cleared after key deletion, got %+v err=%v", reloaded, err)
	}
}

func TestParseOCISerialTarget(t *testing.T) {
	connStr := `ssh -o ProxyCommand='ssh -W %h:%p -p 443 ocid1.instanceconsoleconnection.oc1.ap-tokyo-1.conn123@instance-console.ap-tokyo-1.oraclecloud.com' ocid1.instance.oc1.ap-tokyo-1.inst456`
	target := ParseOCISerialTarget(connStr, "ap-tokyo-1", "fallback-conn", "fallback-inst")
	if target.JumpHost != "instance-console.ap-tokyo-1.oraclecloud.com:443" {
		t.Fatalf("unexpected JumpHost: %s", target.JumpHost)
	}
	if target.JumpUser != "ocid1.instanceconsoleconnection.oc1.ap-tokyo-1.conn123" {
		t.Fatalf("unexpected JumpUser: %s", target.JumpUser)
	}
	if target.TargetUser != "ocid1.instance.oc1.ap-tokyo-1.inst456" || target.TargetHost != "ocid1.instance.oc1.ap-tokyo-1.inst456:22" {
		t.Fatalf("unexpected Target: %+v", target)
	}

	// Fallback when connectionString is empty
	fb := ParseOCISerialTarget("", "us-ashburn-1", "conn-id", "inst-id")
	if fb.JumpHost != "instance-console.us-ashburn-1.oraclecloud.com:443" || fb.JumpUser != "conn-id" || fb.TargetHost != "inst-id:22" {
		t.Fatalf("unexpected fallback target: %+v", fb)
	}
}

func TestDialSSHCapturesHostFingerprint(t *testing.T) {
	hostKeyPair, err := GenerateEphemeralRSAKey()
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}

	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "pass123" {
				return &ssh.Permissions{}, nil
			}
			return nil, os.ErrPermission
		},
	}
	srvCfg.AddHostKey(hostKeyPair.Signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		sConn, chans, reqs, err := ssh.NewServerConn(conn, srvCfg)
		if err != nil {
			return
		}
		defer sConn.Close()
		go ssh.DiscardRequests(reqs)
		for range chans {
		}
	}()

	dialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
	cli, fp, err := DialSSH(context.Background(), dialFn, ln.Addr().String(), "tester", []ssh.AuthMethod{ssh.Password("pass123")})
	if err != nil {
		t.Fatalf("DialSSH failed: %v", err)
	}
	defer cli.Close()
	if fp != hostKeyPair.Fingerprint {
		t.Fatalf("expected fingerprint %q, got %q", hostKeyPair.Fingerprint, fp)
	}
}
