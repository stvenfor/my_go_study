package grpcdelivery

import "testing"

func TestDecimalToCents(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"", 0, false},
		{"0", 0, false},
		{"12", 1200, false},
		{"12.3", 1230, false},
		{"12.34", 1234, false},
		{"0.05", 5, false},
		{"-1.20", -120, false},
		{"9.999", 999, false}, // 超出两位截断，与 numeric(10,2) 一致
		{"abc", 0, true},
	}
	for _, c := range cases {
		got, err := decimalToCents(c.in)
		if c.wantErr {
			if err == nil {
				t.Fatalf("decimalToCents(%q) 期望报错，实际 %d", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("decimalToCents(%q) 报错: %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("decimalToCents(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestCentsToDecimal(t *testing.T) {
	cases := map[int64]string{
		0:      "0.00",
		5:      "0.05",
		1230:   "12.30",
		1234:   "12.34",
		-120:   "-1.20",
		100000: "1000.00",
	}
	for in, want := range cases {
		if got := centsToDecimal(in); got != want {
			t.Fatalf("centsToDecimal(%d) = %q, want %q", in, got, want)
		}
	}
}
