package traffic

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lqqyt2423/go-mitmproxy/cert"
)

const (
	caDirName  = "_ca"
	caKeyName  = "mitmproxy-ca.pem"
	caCertName = "mitmproxy-ca-cert.pem"
	caCerName  = "mitmproxy-ca-cert.cer"
	maxCABytes = 1 << 20
)

// loadCA reads an existing CA from dir/_ca through an os.Root handle or creates
// a fresh CA directly into dir/_ca (private key at 0600 from creation, certs
// at 0644), never passing filesystem paths to go-mitmproxy's CA loader.
func loadCA(dir string) (cert.CA, error) {
	if err := checkCATree(dir); err != nil {
		return nil, err
	}
	caRoot, err := os.OpenRoot(filepath.Join(dir, caDirName))
	if err != nil {
		return nil, err
	}
	defer caRoot.Close()

	keyFile, err := caRoot.OpenFile(caKeyName, os.O_RDONLY, 0)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		for _, certFile := range []string{caCertName, caCerName} {
			if _, stErr := caRoot.Lstat(certFile); stErr == nil {
				return nil, fmt.Errorf("CA certificate %s exists without private key %s", certFile, caKeyName)
			} else if !os.IsNotExist(stErr) {
				return nil, stErr
			}
		}
		mem, err := cert.NewSelfSignCAMemory()
		if err != nil {
			return nil, err
		}
		sc, ok := mem.(*cert.SelfSignCA)
		if !ok {
			return nil, errors.New("unexpected CA implementation")
		}
		keyAndCert, certOnly, err := encodeCAPEM(sc)
		if err != nil {
			return nil, err
		}
		if err := writeRootFileExclusive(caRoot, caKeyName, keyAndCert, 0o600); err != nil {
			return nil, err
		}
		if err := writeRootFileExclusive(caRoot, caCertName, certOnly, 0o644); err != nil {
			return nil, err
		}
		if err := writeRootFileExclusive(caRoot, caCerName, certOnly, 0o644); err != nil {
			return nil, err
		}
		return sc, nil
	}
	defer keyFile.Close()

	fi, err := keyFile.Stat()
	if err != nil {
		return nil, err
	}
	if err := verifyCAEntry(caKeyName, fi); err != nil {
		return nil, err
	}
	rawKey, err := io.ReadAll(io.LimitReader(keyFile, maxCABytes+1))
	if err != nil {
		return nil, err
	}
	if len(rawKey) > maxCABytes {
		return nil, fmt.Errorf("%s exceeds maximum allowed size", caKeyName)
	}
	priv, rootCert, err := parseCAPEM(rawKey)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", caKeyName, err)
	}
	if err := restrictCAKeyFile(keyFile, fi); err != nil {
		return nil, err
	}

	mem, err := cert.NewSelfSignCAMemory()
	if err != nil {
		return nil, err
	}
	sc, ok := mem.(*cert.SelfSignCA)
	if !ok {
		return nil, errors.New("unexpected CA implementation")
	}
	sc.PrivateKey = *priv
	sc.RootCert = *rootCert

	_, certOnly, err := encodeCAPEM(sc)
	if err != nil {
		return nil, err
	}
	for _, certFile := range []string{caCertName, caCerName} {
		cfi, stErr := caRoot.Lstat(certFile)
		if stErr == nil {
			if err := verifyCAEntry(certFile, cfi); err != nil {
				return nil, err
			}
			continue
		}
		if !os.IsNotExist(stErr) {
			return nil, stErr
		}
		if err := writeRootFileExclusive(caRoot, certFile, certOnly, 0o644); err != nil {
			return nil, err
		}
	}
	return sc, nil
}

func writeRootFileExclusive(root *os.Root, name string, data []byte, perm os.FileMode) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if werr != nil {
		_ = f.Close()
		_ = root.Remove(name)
		return werr
	}
	if cerr := f.Close(); cerr != nil {
		_ = root.Remove(name)
		return cerr
	}
	return nil
}

func encodeCAPEM(sc *cert.SelfSignCA) (keyAndCert, certOnly []byte, err error) {
	keyDER, err := x509.MarshalPKCS8PrivateKey(&sc.PrivateKey)
	if err != nil {
		return nil, nil, err
	}
	var certBuf bytes.Buffer
	if err := pem.Encode(&certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: sc.RootCert.Raw}); err != nil {
		return nil, nil, err
	}
	var keyBuf bytes.Buffer
	if err := pem.Encode(&keyBuf, &pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}); err != nil {
		return nil, nil, err
	}
	keyBuf.Write(certBuf.Bytes())
	return keyBuf.Bytes(), certBuf.Bytes(), nil
}

func parseCAPEM(raw []byte) (*rsa.PrivateKey, *x509.Certificate, error) {
	keyBlock, rest := pem.Decode(raw)
	if keyBlock == nil {
		return nil, nil, errors.New("missing PRIVATE KEY block")
	}
	certBlock, _ := pem.Decode(rest)
	if certBlock == nil {
		return nil, nil, errors.New("missing CERTIFICATE block")
	}
	var priv *rsa.PrivateKey
	parsed, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		if strings.Contains(err.Error(), "use ParsePKCS1PrivateKey instead") {
			priv, err = x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
			if err != nil {
				return nil, nil, err
			}
		} else {
			return nil, nil, err
		}
	} else {
		k, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, nil, errors.New("unexpected non-RSA CA private key")
		}
		priv = k
	}
	rootCert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	return priv, rootCert, nil
}
