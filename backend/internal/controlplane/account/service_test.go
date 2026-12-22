package account

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestPasswordAndEmailValidation(t *testing.T) {
	for _, password := range []string{"short", strings.Repeat("a", 73), string([]byte{0xff}) + strings.Repeat("a", 20)} {
		_, err := HashPassword(password)
		require.ErrorIs(t, err, ErrInvalidInput)
	}
	hash, err := HashPassword("a-long-account-password")
	require.NoError(t, err)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte("a-long-account-password")))
	_, err = HashPassword("123456")
	require.NoError(t, err)
	for _, email := range []string{"invalid", "Person <person@example.com>", "name@example.com\r\nX: header"} {
		_, err := NormalizeEmail(email)
		require.ErrorIs(t, err, ErrInvalidInput)
	}
	email, err := NormalizeEmail(" Person@Example.COM ")
	require.NoError(t, err)
	require.Equal(t, "person@example.com", email)
}

func TestPublicOriginValidation(t *testing.T) {
	for _, origin := range []string{"", "https://rock.example.com", "http://localhost:8090", "http://127.0.0.1:8090",
		"http://10.0.0.1:31887", "http://172.16.0.1", "http://172.31.255.254", "http://192.168.1.1:65535"} {
		require.NoError(t, ValidateOrigin(origin), origin)
	}
	for _, origin := range []string{"http://rock.example.com", "https://user:pass@rock.example.com", "https://rock.example.com/", "https://rock.example.com/?query=1", "//rock.example.com",
		"http://172.15.0.1", "http://172.32.0.1", "http://192.169.0.1", "http://10.0.0.1.example.com", "http://10.0.0.256",
		"http://10.0.0.1:0", "http://10.0.0.1:65536", "http://10.0.0.1:", "http://10.0.0.1?", "http://10.0.0.1#", "http://[10.0.0.1]"} {
		require.Error(t, ValidateOrigin(origin), origin)
	}
}
