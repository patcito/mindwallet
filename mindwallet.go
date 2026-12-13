package main

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/btcsuite/btcutil/base58"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/patcito/monero"
	"github.com/patcito/monero/crypto"
	"github.com/vsergeev/btckeygenie/btckey"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/pbkdf2"
	"golang.org/x/term"
)

type cliConfig struct {
	currency   string
	hashPad    byte
	passphrase string
	salt       string
	strong     string
	inline     bool
	showHelp   bool
}

func writeUsage(w io.Writer, prog string) {
	fmt.Fprintf(w, "Usage:\n")
	fmt.Fprintf(w, "  %s <currency> [strength]                          (interactive no-echo prompt, default)\n", prog)
	fmt.Fprintf(w, "  %s <currency> <password> <passphrase> [strength]  (inline, for quick tests)\n\n", prog)
	fmt.Fprintf(w, "Currencies: bitcoin, monero, litecoin, ethereum\n")
	fmt.Fprintf(w, "Strength:   normal (default), strong, super_strong, ridiculously_strong\n\n")
	fmt.Fprintf(w, "Examples:\n")
	fmt.Fprintf(w, "  %s ethereum\n", prog)
	fmt.Fprintf(w, "  %s ethereum strong\n", prog)
	fmt.Fprintf(w, "  %s ethereum MyPassword MyPassphrase\n\n", prog)
}

func usage() {
	writeUsage(os.Stderr, os.Args[0])
	os.Exit(1)
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "%s\n", err)
	os.Exit(1)
}

func currencyHashPad(currency string) (byte, bool) {
	switch currency {
	case "bitcoin":
		return 1, true
	case "litecoin":
		return 2, true
	case "monero":
		return 3, true
	case "ethereum":
		return 4, true
	default:
		return 0, false
	}
}

func isValidStrength(s string) bool {
	switch s {
	case "", "normal", "strong", "super_strong", "ridiculously_strong":
		return true
	default:
		return false
	}
}

func parseArgs(args []string) (cliConfig, error) {
	for _, a := range args[1:] {
		if a == "-h" || a == "--help" {
			return cliConfig{showHelp: true}, nil
		}
	}

	if len(args) < 2 || len(args) > 5 {
		return cliConfig{}, errors.New("invalid number of arguments")
	}

	currency := args[1]
	hashPad, ok := currencyHashPad(currency)
	if !ok {
		return cliConfig{}, fmt.Errorf("unknown currency %q", currency)
	}

	cfg := cliConfig{
		currency: currency,
		hashPad:  hashPad,
	}

	switch len(args) {
	case 2:
		// Interactive no-echo prompt (default), normal strength.
		cfg.inline = false
	case 3:
		// Interactive no-echo prompt (default) with explicit strength.
		if !isValidStrength(args[2]) {
			return cliConfig{}, fmt.Errorf("unknown strength %q (use normal, strong, super_strong, or ridiculously_strong; to pass password and passphrase inline, provide both)", args[2])
		}
		cfg.strong = args[2]
		cfg.inline = false
	case 4:
		// Inline password and passphrase for quick tests.
		cfg.passphrase = args[2]
		cfg.salt = args[3]
		cfg.inline = true
	case 5:
		// Inline password, passphrase, and strength.
		if !isValidStrength(args[4]) {
			return cliConfig{}, fmt.Errorf("unknown strength %q", args[4])
		}
		cfg.passphrase = args[2]
		cfg.salt = args[3]
		cfg.strong = args[4]
		cfg.inline = true
	}

	return cfg, nil
}

type secretPrompt struct {
	in         io.Reader
	promptOut  io.Writer
	isTTY      func() bool
	readNoEcho func() ([]byte, error)
}

func defaultSecretPrompt() *secretPrompt {
	fd := int(os.Stdin.Fd())
	return &secretPrompt{
		in:         os.Stdin,
		promptOut:  os.Stderr,
		isTTY:      func() bool { return term.IsTerminal(fd) },
		readNoEcho: func() ([]byte, error) { return term.ReadPassword(fd) },
	}
}

func (p *secretPrompt) readSecrets() (string, string, error) {
	if p.isTTY() {
		pw, err := p.readTTYLine("Password: ")
		if err != nil {
			return "", "", fmt.Errorf("reading password: %w", err)
		}
		salt, err := p.readTTYLine("Passphrase (salt): ")
		if err != nil {
			return "", "", fmt.Errorf("reading passphrase: %w", err)
		}
		return pw, salt, nil
	}

	br := bufio.NewReader(p.in)
	pw, err := readPipedLine(br)
	if err != nil {
		return "", "", fmt.Errorf("reading password from stdin: %w", err)
	}
	salt, err := readPipedLine(br)
	if err != nil {
		return "", "", fmt.Errorf("reading passphrase from stdin: %w", err)
	}
	return pw, salt, nil
}

func (p *secretPrompt) readTTYLine(prompt string) (string, error) {
	if _, err := fmt.Fprint(p.promptOut, prompt); err != nil {
		return "", err
	}
	raw, err := p.readNoEcho()
	_, _ = fmt.Fprintln(p.promptOut)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(raw), "\r\n"), nil
}

func readPipedLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return "", io.EOF
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func deriveSeed(passphrase, salt string, hashPad byte, strong string, progress io.Writer) [32]byte {
	var result [32]byte
	var key []byte

	_passphrase := fmt.Sprint(passphrase, string(rune(hashPad)))
	_salt := fmt.Sprint(salt, string(rune(hashPad)))
	if strong == "strong" {
		fmt.Fprintf(progress, "\n\n Depending on your CPU, this make take up to 4 minute or more\n\n")
		key = argon2.IDKey([]byte(_passphrase), []byte(_salt), 256, 10*256*1024, 32, 32)
	} else if strong == "super_strong" {
		fmt.Fprintf(progress, "\n\n Depending on your CPU, this make take up to 8 minutes or more\n\n")
		key = argon2.IDKey([]byte(_passphrase), []byte(_salt), 512, 15*256*1024, 32, 32)
	} else if strong == "ridiculously_strong" {
		fmt.Fprintf(progress, "\n\n Depending on your CPU, this make take up to 20 minutes or more, you've been warned!\n\n")
		key = argon2.IDKey([]byte(_passphrase), []byte(_salt), 1024, 20*256*1024, 32, 32)
	} else {
		fmt.Fprintf(progress, "\n\n Depending on your CPU, this make take up to 10 seconds, you've been warned!\n\n")
		key = argon2.IDKey([]byte(_passphrase), []byte(_salt), 8, 10*256*1024, 32, 32)
	}

	_passphrase = fmt.Sprint(passphrase, string(rune(hashPad+1)))
	_salt = fmt.Sprint(salt, string(rune(hashPad+1)))
	fmt.Fprintf(progress, "\n\n Now generating pbkdf2 key\n\n")

	key2 := pbkdf2.Key([]byte(_passphrase), []byte(_salt), 65536, 32, sha256.New)

	for i := 0; i < len(key); i++ {
		result[i] = key[i] ^ key2[i]
	}
	return result
}

func main() {
	var priv btckey.PrivateKey

	cfg, err := parseArgs(os.Args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n\n", err)
		usage()
	}
	if cfg.showHelp {
		writeUsage(os.Stdout, os.Args[0])
		os.Exit(0)
	}

	if !cfg.inline {
		pw, salt, err := defaultSecretPrompt().readSecrets()
		if err != nil {
			fail(err)
		}
		cfg.passphrase = pw
		cfg.salt = salt
	}

	start := time.Now()

	if cfg.inline {
		fmt.Printf("Passphrase: %s\nSalt: %s\nHashPad: %d\n", cfg.passphrase, cfg.salt, cfg.hashPad)
	} else {
		fmt.Printf("HashPad: %d\n", cfg.hashPad)
	}

	result := deriveSeed(cfg.passphrase, cfg.salt, cfg.hashPad, cfg.strong, os.Stdout)
	fmt.Printf("Seed: %x\n", result)

	if cfg.currency == "bitcoin" {
		priv.FromBytes(result[:])
		privkey := priv.ToWIF()
		address_uncompressed := priv.ToAddressUncompressed()
		fmt.Printf("Bitcoin Address: %s\n", address_uncompressed)
		fmt.Printf("Private Key: %s\n", privkey)

	} else if cfg.currency == "litecoin" {
		var version byte = 48
		priv.FromBytes(result[:])
		privkey := base58.CheckEncode(result[:], version+0x80)
		addr_bytes, ver, err := base58.CheckDecode(priv.ToAddressUncompressed())
		if err != nil || ver != 0 {
			fail(err)
		}
		address_uncompressed := base58.CheckEncode(addr_bytes, version)
		fmt.Printf("Litecoin Address: %s\n", address_uncompressed)
		fmt.Printf("Private Key: %s\n", privkey)

	} else if cfg.currency == "ethereum" {
		priv.FromBytes(result[:])
		privkey := priv.ToBytesUncompressed()
		address := ethcrypto.Keccak256(privkey[1:])[12:]

		fmt.Printf("Ethereum Address: 0x%x\n", address)
		fmt.Printf("Private Key: %x\n", result)

	} else if cfg.currency == "monero" {
		var secret [32]byte
		var view_secret [32]byte
		var spend_secret [32]byte
		crypto.SecretFromSeed(&secret, &result)
		account, err := monero.RecoverAccount(secret)
		if err != nil {
			fail(err)
		}
		spend_secret = account.Secret()
		crypto.ViewFromSpend(&view_secret, &spend_secret)
		fmt.Printf("Address: %s\n", account.Address().String())
		fmt.Printf("Private Spend Key: %x\n", spend_secret)
		fmt.Printf("Private View Key: %x\n", view_secret)
		mnemonic, err := account.Mnemonic()
		if err != nil {
			fail(err)
		}
		fmt.Printf("Mnemonic: %s\n", mnemonic)
	}
	t := time.Now()
	elapsed := t.Sub(start)
	fmt.Printf("Elapsed time: %s\n", elapsed)
}
