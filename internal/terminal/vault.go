package terminal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const vaultVersion = 1

type vaultFile struct {
	Version  int                       `json:"version"`
	Keys     []storedSSHKey            `json:"keys"`
	Profiles map[string]storedProfile  `json:"profiles"`
}

type storedSSHKey struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Remark              string `json:"remark,omitempty"`
	Fingerprint         string `json:"fingerprint,omitempty"`
	EncryptedPrivateKey string `json:"encrypted_private_key"`
	EncryptedPassphrase string `json:"encrypted_passphrase,omitempty"`
	HasPassphrase       bool   `json:"has_passphrase"`
	CreatedAt           string `json:"created_at"`
	UpdatedAt           string `json:"updated_at"`
}

type storedProfile struct {
	ID                  string `json:"id"`
	Kind                string `json:"kind"` // "vm" | "custom"
	Label               string `json:"label,omitempty"`
	Provider            string `json:"provider,omitempty"`
	Account             string `json:"account,omitempty"`
	VM                  string `json:"vm,omitempty"`
	Host                string `json:"host,omitempty"`
	Port                int    `json:"port"`
	Username            string `json:"username"`
	IPPreference        string `json:"ip_preference,omitempty"` // "auto" | "ipv4" | "ipv6"
	AuthType            string `json:"auth_type"`               // "password" | "key" | "saved_key"
	SavedKeyID          string `json:"saved_key_id,omitempty"`
	ProxyID             string `json:"proxy_id,omitempty"`
	EncryptedPassword   string `json:"encrypted_password,omitempty"`
	EncryptedPrivateKey string `json:"encrypted_private_key,omitempty"`
	EncryptedPassphrase string `json:"encrypted_passphrase,omitempty"`
	HasPassword         bool   `json:"has_password"`
	HasPrivateKey       bool   `json:"has_private_key"`
	HasPassphrase       bool   `json:"has_passphrase"`
	UpdatedAt           string `json:"updated_at"`
}

// Public views returned over HTTP (never contain plaintext secrets).

type SSHKeyView struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Remark        string `json:"remark,omitempty"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	HasPassphrase bool   `json:"has_passphrase"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

type SSHProfileView struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Label         string `json:"label,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Account       string `json:"account,omitempty"`
	VM            string `json:"vm,omitempty"`
	Host          string `json:"host,omitempty"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	IPPreference  string `json:"ip_preference,omitempty"`
	AuthType      string `json:"auth_type"`
	SavedKeyID    string `json:"saved_key_id,omitempty"`
	ProxyID       string `json:"proxy_id,omitempty"`
	HasPassword   bool   `json:"has_password"`
	HasPrivateKey bool   `json:"has_private_key"`
	HasPassphrase bool   `json:"has_passphrase"`
	UpdatedAt     string `json:"updated_at"`
}

type SSHKeyInput struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Remark     string `json:"remark"`
	PrivateKey string `json:"private_key"`
	Passphrase string `json:"passphrase"`
}

type SSHProfileInput struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"` // "vm" | "custom"
	Label        string `json:"label"`
	Provider     string `json:"provider"`
	Account      string `json:"account"`
	VM           string `json:"vm"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	IPPreference string `json:"ip_preference"`
	AuthType     string `json:"auth_type"` // "password" | "key" | "saved_key"
	SavedKeyID   string `json:"saved_key_id"`
	ProxyID      string `json:"proxy_id"`
	Password     string `json:"password"`
	PrivateKey   string `json:"private_key"`
	Passphrase   string `json:"passphrase"`
}

type DecryptedCredentials struct {
	Password   string
	PrivateKey string
	Passphrase string
}

type Vault struct {
	mu        sync.Mutex
	vaultPath string
	keyPath   string
}

func NewVault(vaultPath, keyPath string) *Vault {
	return &Vault{
		vaultPath: vaultPath,
		keyPath:   keyPath,
	}
}

func VMProfileID(provider, account, vm string) string {
	return fmt.Sprintf("vm:%s:%s:%s",
		strings.ToLower(strings.TrimSpace(provider)),
		strings.TrimSpace(account),
		strings.TrimSpace(vm),
	)
}

func (v *Vault) ListKeys() ([]SSHKeyView, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	vf, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]SSHKeyView, 0, len(vf.Keys))
	for _, k := range vf.Keys {
		out = append(out, SSHKeyView{
			ID:            k.ID,
			Name:          k.Name,
			Remark:        k.Remark,
			Fingerprint:   k.Fingerprint,
			HasPassphrase: k.HasPassphrase,
			CreatedAt:     k.CreatedAt,
			UpdatedAt:     k.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (v *Vault) SaveKey(in SSHKeyInput) (*SSHKeyView, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, fmt.Errorf("密钥名称不能为空")
	}

	vf, err := v.loadLocked()
	if err != nil {
		return nil, err
	}

	var existing *storedSSHKey
	existingIdx := -1
	if strings.TrimSpace(in.ID) != "" {
		for i := range vf.Keys {
			if vf.Keys[i].ID == strings.TrimSpace(in.ID) {
				existing = &vf.Keys[i]
				existingIdx = i
				break
			}
		}
	}
	for i := range vf.Keys {
		if strings.EqualFold(vf.Keys[i].Name, name) && i != existingIdx {
			return nil, fmt.Errorf("密钥名称 %q 已存在", name)
		}
	}

	rawKey := strings.TrimSpace(in.PrivateKey)
	if rawKey == "" && existing == nil {
		return nil, fmt.Errorf("请粘贴或上传 SSH 私钥")
	}

	masterKey, err := v.ensureMasterKeyLocked()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	rec := storedSSHKey{
		ID:        strings.TrimSpace(in.ID),
		Name:      name,
		Remark:    strings.TrimSpace(in.Remark),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if existing != nil {
		rec = *existing
		rec.Name = name
		rec.Remark = strings.TrimSpace(in.Remark)
		rec.UpdatedAt = now
	}
	if rec.ID == "" {
		rec.ID = "key-" + randomHex(8)
	}

	if rawKey != "" {
		signer, err := ParsePrivateKeySigner(rawKey, in.Passphrase)
		if err != nil {
			return nil, fmt.Errorf("私钥格式或口令无效: %w", err)
		}
		rec.Fingerprint = ssh.FingerprintSHA256(signer.PublicKey())
		encKey, err := encryptAESGCM(masterKey, []byte(rawKey))
		if err != nil {
			return nil, err
		}
		rec.EncryptedPrivateKey = encKey
		if in.Passphrase != "" {
			encPass, err := encryptAESGCM(masterKey, []byte(in.Passphrase))
			if err != nil {
				return nil, err
			}
			rec.EncryptedPassphrase = encPass
			rec.HasPassphrase = true
		} else {
			rec.EncryptedPassphrase = ""
			rec.HasPassphrase = false
		}
	} else if in.Passphrase != "" && existing != nil {
		// Verify passphrase against existing encrypted private key before updating.
		plainKey, err := decryptAESGCM(masterKey, existing.EncryptedPrivateKey)
		if err != nil {
			return nil, fmt.Errorf("解密现有私钥失败: %w", err)
		}
		if _, err := ParsePrivateKeySigner(string(plainKey), in.Passphrase); err != nil {
			return nil, fmt.Errorf("私钥口令验证失败: %w", err)
		}
		encPass, err := encryptAESGCM(masterKey, []byte(in.Passphrase))
		if err != nil {
			return nil, err
		}
		rec.EncryptedPassphrase = encPass
		rec.HasPassphrase = true
	}

	if existingIdx >= 0 {
		vf.Keys[existingIdx] = rec
	} else {
		vf.Keys = append(vf.Keys, rec)
	}

	if err := v.saveLocked(vf); err != nil {
		return nil, err
	}
	return &SSHKeyView{
		ID:            rec.ID,
		Name:          rec.Name,
		Remark:        rec.Remark,
		Fingerprint:   rec.Fingerprint,
		HasPassphrase: rec.HasPassphrase,
		CreatedAt:     rec.CreatedAt,
		UpdatedAt:     rec.UpdatedAt,
	}, nil
}

func (v *Vault) DeleteKey(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("密钥 ID 不能为空")
	}
	vf, err := v.loadLocked()
	if err != nil {
		return err
	}
	next := make([]storedSSHKey, 0, len(vf.Keys))
	removed := false
	for _, k := range vf.Keys {
		if k.ID == id {
			removed = true
			continue
		}
		next = append(next, k)
	}
	if !removed {
		return fmt.Errorf("密钥不存在")
	}
	vf.Keys = next
	// Clear references in profiles if any profile pointed to this key.
	for pid, p := range vf.Profiles {
		if p.SavedKeyID == id {
			p.SavedKeyID = ""
			vf.Profiles[pid] = p
		}
	}
	return v.saveLocked(vf)
}

func (v *Vault) ResolveKey(id string) (privateKey, passphrase string, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return "", "", fmt.Errorf("未指定已保存密钥")
	}
	vf, err := v.loadLocked()
	if err != nil {
		return "", "", err
	}
	for _, k := range vf.Keys {
		if k.ID == id {
			masterKey, err := v.loadMasterKeyLocked()
			if err != nil {
				return "", "", err
			}
			pk, err := decryptAESGCM(masterKey, k.EncryptedPrivateKey)
			if err != nil {
				return "", "", fmt.Errorf("解密密钥失败: %w", err)
			}
			var pass string
			if k.EncryptedPassphrase != "" {
				pp, err := decryptAESGCM(masterKey, k.EncryptedPassphrase)
				if err != nil {
					return "", "", fmt.Errorf("解密密钥口令失败: %w", err)
				}
				pass = string(pp)
			}
			return string(pk), pass, nil
		}
	}
	return "", "", fmt.Errorf("找不到指定的已保存密钥")
}

func (v *Vault) GetProfile(id string) (*SSHProfileView, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	vf, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	p, ok := vf.Profiles[strings.TrimSpace(id)]
	if !ok {
		return nil, nil
	}
	view := profileToView(p)
	return &view, nil
}

func (v *Vault) ListProfiles(kind string) ([]SSHProfileView, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	vf, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	out := make([]SSHProfileView, 0, len(vf.Profiles))
	for _, p := range vf.Profiles {
		if kind != "" && !strings.EqualFold(p.Kind, kind) {
			continue
		}
		out = append(out, profileToView(p))
	}
	sort.Slice(out, func(i, j int) bool {
		li := strings.ToLower(out[i].Label + out[i].Host + out[i].ID)
		lj := strings.ToLower(out[j].Label + out[j].Host + out[j].ID)
		return li < lj
	})
	return out, nil
}

func (v *Vault) SaveProfile(in SSHProfileInput) (*SSHProfileView, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	vf, err := v.loadLocked()
	if err != nil {
		return nil, err
	}
	if vf.Profiles == nil {
		vf.Profiles = make(map[string]storedProfile)
	}

	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind != "custom" {
		kind = "vm"
	}
	id := strings.TrimSpace(in.ID)
	if kind == "vm" {
		if strings.TrimSpace(in.Provider) == "" || strings.TrimSpace(in.Account) == "" || strings.TrimSpace(in.VM) == "" {
			return nil, fmt.Errorf("VM 标识不完整")
		}
		id = VMProfileID(in.Provider, in.Account, in.VM)
	} else {
		if strings.TrimSpace(in.Host) == "" {
			return nil, fmt.Errorf("自定义主机地址不能为空")
		}
		if id == "" {
			id = "custom:" + randomHex(8)
		}
	}

	port := in.Port
	if port <= 0 || port > 65535 {
		port = 22
	}
	authType := strings.ToLower(strings.TrimSpace(in.AuthType))
	switch authType {
	case "password", "key", "saved_key":
	default:
		authType = "password"
	}

	ipPref := strings.ToLower(strings.TrimSpace(in.IPPreference))
	if ipPref != "ipv4" && ipPref != "ipv6" {
		ipPref = "auto"
	}

	prev := vf.Profiles[id]
	rec := storedProfile{
		ID:                  id,
		Kind:                kind,
		Label:               strings.TrimSpace(in.Label),
		Provider:            strings.ToLower(strings.TrimSpace(in.Provider)),
		Account:             strings.TrimSpace(in.Account),
		VM:                  strings.TrimSpace(in.VM),
		Host:                strings.TrimSpace(in.Host),
		Port:                port,
		Username:            strings.TrimSpace(in.Username),
		IPPreference:        ipPref,
		AuthType:            authType,
		SavedKeyID:          strings.TrimSpace(in.SavedKeyID),
		ProxyID:             strings.TrimSpace(in.ProxyID),
		EncryptedPassword:   prev.EncryptedPassword,
		EncryptedPrivateKey: prev.EncryptedPrivateKey,
		EncryptedPassphrase: prev.EncryptedPassphrase,
		HasPassword:         prev.HasPassword,
		HasPrivateKey:       prev.HasPrivateKey,
		HasPassphrase:       prev.HasPassphrase,
		UpdatedAt:           time.Now().UTC().Format(time.RFC3339),
	}

	needsMaster := in.Password != "" || strings.TrimSpace(in.PrivateKey) != "" || in.Passphrase != ""
	var masterKey []byte
	if needsMaster {
		masterKey, err = v.ensureMasterKeyLocked()
		if err != nil {
			return nil, err
		}
	}

	if in.Password != "" {
		enc, err := encryptAESGCM(masterKey, []byte(in.Password))
		if err != nil {
			return nil, err
		}
		rec.EncryptedPassword = enc
		rec.HasPassword = true
	}
	if pk := strings.TrimSpace(in.PrivateKey); pk != "" {
		if _, err := ParsePrivateKeySigner(pk, in.Passphrase); err != nil {
			return nil, fmt.Errorf("私钥格式或口令无效: %w", err)
		}
		enc, err := encryptAESGCM(masterKey, []byte(pk))
		if err != nil {
			return nil, err
		}
		rec.EncryptedPrivateKey = enc
		rec.HasPrivateKey = true
		if in.Passphrase != "" {
			encPass, err := encryptAESGCM(masterKey, []byte(in.Passphrase))
			if err != nil {
				return nil, err
			}
			rec.EncryptedPassphrase = encPass
			rec.HasPassphrase = true
		} else {
			rec.EncryptedPassphrase = ""
			rec.HasPassphrase = false
		}
	}

	// Clean up unused secret types when auth type changes explicitly.
	switch authType {
	case "saved_key":
		rec.EncryptedPassword = ""
		rec.HasPassword = false
		rec.EncryptedPrivateKey = ""
		rec.HasPrivateKey = false
		rec.EncryptedPassphrase = ""
		rec.HasPassphrase = false
	case "password":
		rec.SavedKeyID = ""
		rec.EncryptedPrivateKey = ""
		rec.HasPrivateKey = false
		rec.EncryptedPassphrase = ""
		rec.HasPassphrase = false
	case "key":
		rec.SavedKeyID = ""
		rec.EncryptedPassword = ""
		rec.HasPassword = false
	}

	vf.Profiles[id] = rec
	if err := v.saveLocked(vf); err != nil {
		return nil, err
	}
	view := profileToView(rec)
	return &view, nil
}

func (v *Vault) DeleteProfile(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("配置 ID 不能为空")
	}
	vf, err := v.loadLocked()
	if err != nil {
		return err
	}
	if _, ok := vf.Profiles[id]; !ok {
		return nil
	}
	delete(vf.Profiles, id)
	return v.saveLocked(vf)
}

func (v *Vault) ResolveProfileCredentials(id string) (*SSHProfileView, *DecryptedCredentials, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	vf, err := v.loadLocked()
	if err != nil {
		return nil, nil, err
	}
	p, ok := vf.Profiles[strings.TrimSpace(id)]
	if !ok {
		return nil, nil, fmt.Errorf("未找到已保存的连接配置")
	}
	view := profileToView(p)
	creds := &DecryptedCredentials{}

	if p.EncryptedPassword == "" && p.EncryptedPrivateKey == "" && p.EncryptedPassphrase == "" {
		return &view, creds, nil
	}

	masterKey, err := v.loadMasterKeyLocked()
	if err != nil {
		return nil, nil, err
	}
	if p.EncryptedPassword != "" {
		b, err := decryptAESGCM(masterKey, p.EncryptedPassword)
		if err != nil {
			return nil, nil, fmt.Errorf("解密已保存密码失败: %w", err)
		}
		creds.Password = string(b)
	}
	if p.EncryptedPrivateKey != "" {
		b, err := decryptAESGCM(masterKey, p.EncryptedPrivateKey)
		if err != nil {
			return nil, nil, fmt.Errorf("解密已保存私钥失败: %w", err)
		}
		creds.PrivateKey = string(b)
	}
	if p.EncryptedPassphrase != "" {
		b, err := decryptAESGCM(masterKey, p.EncryptedPassphrase)
		if err != nil {
			return nil, nil, fmt.Errorf("解密已保存私钥口令失败: %w", err)
		}
		creds.Passphrase = string(b)
	}
	return &view, creds, nil
}

func ParsePrivateKeySigner(pemText, passphrase string) (ssh.Signer, error) {
	raw := []byte(strings.TrimSpace(pemText))
	if len(raw) == 0 {
		return nil, fmt.Errorf("private key is empty")
	}
	if passphrase != "" {
		return ssh.ParsePrivateKeyWithPassphrase(raw, []byte(passphrase))
	}
	return ssh.ParsePrivateKey(raw)
}

func profileToView(p storedProfile) SSHProfileView {
	return SSHProfileView{
		ID:            p.ID,
		Kind:          p.Kind,
		Label:         p.Label,
		Provider:      p.Provider,
		Account:       p.Account,
		VM:            p.VM,
		Host:          p.Host,
		Port:          p.Port,
		Username:      p.Username,
		IPPreference:  p.IPPreference,
		AuthType:      p.AuthType,
		SavedKeyID:    p.SavedKeyID,
		ProxyID:       p.ProxyID,
		HasPassword:   p.HasPassword,
		HasPrivateKey: p.HasPrivateKey,
		HasPassphrase: p.HasPassphrase,
		UpdatedAt:     p.UpdatedAt,
	}
}

func (v *Vault) loadLocked() (*vaultFile, error) {
	empty := &vaultFile{
		Version:  vaultVersion,
		Keys:     []storedSSHKey{},
		Profiles: map[string]storedProfile{},
	}
	if strings.TrimSpace(v.vaultPath) == "" {
		return empty, nil
	}
	data, err := os.ReadFile(v.vaultPath)
	if err != nil {
		if os.IsNotExist(err) {
			return empty, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return empty, nil
	}
	var vf vaultFile
	if err := json.Unmarshal(data, &vf); err != nil {
		return nil, fmt.Errorf("parse ssh vault: %w", err)
	}
	if vf.Profiles == nil {
		vf.Profiles = map[string]storedProfile{}
	}
	if vf.Keys == nil {
		vf.Keys = []storedSSHKey{}
	}
	return &vf, nil
}

func (v *Vault) saveLocked(vf *vaultFile) error {
	if strings.TrimSpace(v.vaultPath) == "" {
		return fmt.Errorf("ssh vault path is empty")
	}
	vf.Version = vaultVersion
	data, err := json.MarshalIndent(vf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(v.vaultPath, data, 0600)
}

func (v *Vault) loadMasterKeyLocked() ([]byte, error) {
	if envKey := strings.TrimSpace(os.Getenv("SSH_VAULT_KEY")); envKey != "" {
		sum := sha256.Sum256([]byte(envKey))
		return sum[:], nil
	}
	if strings.TrimSpace(v.keyPath) == "" {
		return nil, fmt.Errorf("ssh vault key path is empty")
	}
	raw, err := os.ReadFile(v.keyPath)
	if err != nil {
		return nil, fmt.Errorf("读取 SSH 加密密钥失败: %w", err)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("SSH 加密密钥文件格式无效")
	}
	return key, nil
}

func (v *Vault) ensureMasterKeyLocked() ([]byte, error) {
	if envKey := strings.TrimSpace(os.Getenv("SSH_VAULT_KEY")); envKey != "" {
		sum := sha256.Sum256([]byte(envKey))
		return sum[:], nil
	}
	if key, err := v.loadMasterKeyLocked(); err == nil {
		return key, nil
	}
	if strings.TrimSpace(v.keyPath) == "" {
		return nil, fmt.Errorf("ssh vault key path is empty")
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(v.keyPath, []byte(hex.EncodeToString(key)+"\n"), 0600); err != nil {
		return nil, fmt.Errorf("创建 SSH 加密密钥失败: %w", err)
	}
	return key, nil
}

func encryptAESGCM(key, plaintext []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptAESGCM(key []byte, encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return nil, fmt.Errorf("ciphertext too short")
	}
	return gcm.Open(nil, raw[:ns], raw[ns:], nil)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = io.ReadFull(rand.Reader, b)
	return hex.EncodeToString(b)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(dir, ".tmp-ssh-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
