package tailnet

import "testing"

func TestPlainHTTPReachesOnlyLoopbackOrTailnet(t *testing.T) {
	for address, ok := range map[string]bool{
		"127.0.0.1:8766": true, "[::1]:80": true, "100.75.14.61:80": true, "[fd7a:115c:a1e0::3501:ef2]:80": true,
		"93.184.216.34:80": false, "192.168.1.65:80": false, "[2606:4700::1111]:80": false,
	} {
		if err := PlainHTTPAllowed("tcp", address, nil); (err == nil) != ok {
			t.Errorf("PlainHTTPAllowed(%s) = %v, want allowed=%v", address, err, ok)
		}
	}
}
