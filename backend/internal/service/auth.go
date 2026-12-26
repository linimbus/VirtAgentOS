package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"virtagentos/internal/model"
)

type authData struct {
	Secret string       `json:"secret"`
	Users  []model.User `json:"users"`
}

type AuthService struct {
	mu    sync.Mutex
	path  string
	secret []byte
	users map[string]model.User
}

type tokenClaims struct {
	Sub  string `json:"sub"`
	Role string `json:"role"`
	Iat  int64  `json:"iat"`
	Exp  int64  `json:"exp"`
}

func NewAuthService(path, adminUser, adminPassword string) (*AuthService, error) {
	a := &AuthService{path: path, users: map[string]model.User{}}
	if b, err := os.ReadFile(path); err == nil {
		var d authData
		if json.Unmarshal(b, &d) == nil && d.Secret != "" {
			a.secret, _ = base64.RawStdEncoding.DecodeString(d.Secret)
			for _, u := range d.Users {
				a.users[u.Username] = u
			}
		}
	}
	if len(a.secret) == 0 {
		sec := make([]byte, 32)
		if _, err := rand.Read(sec); err != nil {
			return nil, err
		}
		a.secret = sec
	}
	if len(a.users) == 0 {
		hash, err := bcrypt.GenerateFromPassword([]byte(adminPassword), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		a.users[adminUser] = model.User{Username: adminUser, PasswordHash: string(hash), Role: "admin"}
	}
	if err := a.saveLocked(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *AuthService) saveLocked() error {
	d := authData{Secret: base64.RawStdEncoding.EncodeToString(a.secret)}
	for _, u := range a.users {
		d.Users = append(d.Users, u)
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(a.path, b, 0o600)
}

func (a *AuthService) Login(username, password string) (*model.User, error) {
	a.mu.Lock()
	u, ok := a.users[username]
	secret := a.secret
	a.mu.Unlock()
	if !ok {
		return nil, errors.New("用户名或密码错误")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return nil, errors.New("用户名或密码错误")
	}
	tok, exp, err := signToken(secret, u.Username, u.Role)
	if err != nil {
		return nil, err
	}
	return &model.User{
		Username:  u.Username,
		Role:      u.Role,
		Token:     tok,
		ExpiresAt: exp.Format(time.RFC3339),
	}, nil
}

func signToken(secret []byte, username, role string) (string, time.Time, error) {
	now := time.Now()
	exp := now.Add(24 * time.Hour)
	claims := tokenClaims{Sub: username, Role: role, Iat: now.Unix(), Exp: exp.Unix()}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", exp, err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return body + "." + sig, exp, nil
}

func (a *AuthService) VerifyToken(token string) (*model.User, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, errors.New("invalid token")
	}
	mac := hmac.New(sha256.New, a.secret)
	mac.Write([]byte(parts[0]))
	expected := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(expected, got) {
		return nil, errors.New("invalid token signature")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("invalid token payload")
	}
	var c tokenClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, errors.New("invalid token claims")
	}
	if time.Now().Unix() > c.Exp {
		return nil, errors.New("token expired")
	}
	a.mu.Lock()
	u, ok := a.users[c.Sub]
	a.mu.Unlock()
	if !ok {
		return nil, errors.New("user no longer exists")
	}
	return &model.User{Username: u.Username, Role: u.Role}, nil
}
