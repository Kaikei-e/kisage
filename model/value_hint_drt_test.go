package model_test

import (
	"math"
	"strings"
	"testing"

	lkal "github.com/Kaikei-e/LKAL"
	"github.com/Kaikei-e/kisage/model"
)

type leafDRTCase struct {
	name      string
	val       lkal.Value
	wantValid bool
	// Fuzz seed representation corresponding to buildFuzzLeaf(kind, s1, s2, n, b).
	seedKind uint8
	seedS1   string
	seedS2   string
	seedN    int64
	seedB    bool
}

func leafDRTCases() []leafDRTCase {
	digits100Int := "1" + strings.Repeat("0", 99)
	digits101Int := "1" + strings.Repeat("0", 100)
	digits100Dec := "1" + strings.Repeat("0", 98) + ".5"
	digits101Dec := "1" + strings.Repeat("0", 99) + ".5"
	digits101FracDec := "0." + strings.Repeat("1", 100)

	return []leafDRTCase{
		// Nil
		{name: "nil", val: nil, wantValid: false, seedKind: 14},

		// String
		{name: "string/empty", val: lkal.String(""), wantValid: true, seedKind: 0, seedS1: ""},
		{name: "string/ascii", val: lkal.String("hello world"), wantValid: true, seedKind: 0, seedS1: "hello world"},
		{name: "string/unicode", val: lkal.String("日本語🚀"), wantValid: true, seedKind: 0, seedS1: "日本語🚀"},
		{name: "string/control_chars_valid_utf8", val: lkal.String("\x00\x01\x07\x08\t\n\r\x1b\x1f\x7f"), wantValid: true, seedKind: 0, seedS1: "\x00\x01\x07\x08\t\n\r\x1b\x1f\x7f"},
		{name: "string/invalid_utf8_byte", val: lkal.String("\xff"), wantValid: false, seedKind: 0, seedS1: "\xff"},
		{name: "string/invalid_utf8_suffix", val: lkal.String("ok\xfe"), wantValid: false, seedKind: 0, seedS1: "ok\xfe"},
		{name: "string/invalid_utf8_2byte", val: lkal.String("\xc3\x28"), wantValid: false, seedKind: 0, seedS1: "\xc3\x28"},
		{name: "string/invalid_utf8_surrogate", val: lkal.String("\xed\xa0\x80"), wantValid: false, seedKind: 0, seedS1: "\xed\xa0\x80"},
		{name: "string/invalid_utf8_over_max", val: lkal.String("\xf4\x90\x80\x80"), wantValid: false, seedKind: 0, seedS1: "\xf4\x90\x80\x80"},

		// Int
		{name: "int/zero", val: lkal.Int(0), wantValid: true, seedKind: 1, seedN: 0},
		{name: "int/negative", val: lkal.Int(-42), wantValid: true, seedKind: 1, seedN: -42},
		{name: "int/max_int64", val: lkal.Int(math.MaxInt64), wantValid: true, seedKind: 1, seedN: math.MaxInt64},
		{name: "int/min_int64", val: lkal.Int(math.MinInt64), wantValid: true, seedKind: 1, seedN: math.MinInt64},

		// Bool
		{name: "bool/true", val: lkal.Bool(true), wantValid: true, seedKind: 2, seedB: true},
		{name: "bool/false", val: lkal.Bool(false), wantValid: true, seedKind: 2, seedB: false},

		// Decimal
		{name: "decimal/zero", val: lkal.Decimal("0.0"), wantValid: true, seedKind: 3, seedS1: "0.0"},
		{name: "decimal/neg_zero", val: lkal.Decimal("-0.0"), wantValid: true, seedKind: 3, seedS1: "-0.0"},
		{name: "decimal/neg_zero_trailing", val: lkal.Decimal("-0.000"), wantValid: true, seedKind: 3, seedS1: "-0.000"},
		{name: "decimal/normal", val: lkal.Decimal("0.25"), wantValid: true, seedKind: 3, seedS1: "0.25"},
		{name: "decimal/trailing_zeros", val: lkal.Decimal("2.500"), wantValid: true, seedKind: 3, seedS1: "2.500"},
		{name: "decimal/neg_trailing_zeros", val: lkal.Decimal("-12.3400"), wantValid: true, seedKind: 3, seedS1: "-12.3400"},
		{name: "decimal/100_digits", val: lkal.Decimal(digits100Dec), wantValid: true, seedKind: 3, seedS1: digits100Dec},
		{name: "decimal/neg_100_digits", val: lkal.Decimal("-" + digits100Dec), wantValid: true, seedKind: 3, seedS1: "-" + digits100Dec},
		{name: "decimal/empty", val: lkal.Decimal(""), wantValid: false, seedKind: 3, seedS1: ""},
		{name: "decimal/int_zero", val: lkal.Decimal("0"), wantValid: false, seedKind: 3, seedS1: "0"},
		{name: "decimal/int_no_frac", val: lkal.Decimal("42"), wantValid: false, seedKind: 3, seedS1: "42"},
		{name: "decimal/neg_zero_no_frac", val: lkal.Decimal("-0"), wantValid: false, seedKind: 3, seedS1: "-0"},
		{name: "decimal/leading_zero_00", val: lkal.Decimal("00.5"), wantValid: false, seedKind: 3, seedS1: "00.5"},
		{name: "decimal/leading_zero_01", val: lkal.Decimal("01.5"), wantValid: false, seedKind: 3, seedS1: "01.5"},
		{name: "decimal/neg_leading_zero", val: lkal.Decimal("-01.5"), wantValid: false, seedKind: 3, seedS1: "-01.5"},
		{name: "decimal/plus_sign", val: lkal.Decimal("+1.5"), wantValid: false, seedKind: 3, seedS1: "+1.5"},
		{name: "decimal/leading_dot", val: lkal.Decimal(".5"), wantValid: false, seedKind: 3, seedS1: ".5"},
		{name: "decimal/neg_leading_dot", val: lkal.Decimal("-.5"), wantValid: false, seedKind: 3, seedS1: "-.5"},
		{name: "decimal/trailing_dot", val: lkal.Decimal("1."), wantValid: false, seedKind: 3, seedS1: "1."},
		{name: "decimal/scientific_lower", val: lkal.Decimal("1.5e2"), wantValid: false, seedKind: 3, seedS1: "1.5e2"},
		{name: "decimal/scientific_upper", val: lkal.Decimal("1.5E-2"), wantValid: false, seedKind: 3, seedS1: "1.5E-2"},
		{name: "decimal/underscore", val: lkal.Decimal("1_0.5"), wantValid: false, seedKind: 3, seedS1: "1_0.5"},
		{name: "decimal/leading_space", val: lkal.Decimal(" 1.5"), wantValid: false, seedKind: 3, seedS1: " 1.5"},
		{name: "decimal/trailing_space", val: lkal.Decimal("1.5 "), wantValid: false, seedKind: 3, seedS1: "1.5 "},
		{name: "decimal/two_dots", val: lkal.Decimal("1.2.3"), wantValid: false, seedKind: 3, seedS1: "1.2.3"},
		{name: "decimal/double_minus", val: lkal.Decimal("--1.5"), wantValid: false, seedKind: 3, seedS1: "--1.5"},
		{name: "decimal/nan", val: lkal.Decimal("NaN"), wantValid: false, seedKind: 3, seedS1: "NaN"},
		{name: "decimal/101_digits_int", val: lkal.Decimal(digits101Dec), wantValid: false, seedKind: 3, seedS1: digits101Dec},
		{name: "decimal/101_digits_frac", val: lkal.Decimal(digits101FracDec), wantValid: false, seedKind: 3, seedS1: digits101FracDec},

		// Quantity
		{name: "quantity/normal", val: lkal.Quantity{Number: "512", Unit: "Mi"}, wantValid: true, seedKind: 4, seedS1: "512", seedS2: "Mi"},
		{name: "quantity/zero_s", val: lkal.Quantity{Number: "0", Unit: "s"}, wantValid: true, seedKind: 4, seedS1: "0", seedS2: "s"},
		{name: "quantity/neg_zero_s", val: lkal.Quantity{Number: "-0", Unit: "s"}, wantValid: true, seedKind: 4, seedS1: "-0", seedS2: "s"},
		{name: "quantity/neg_zero_dec_ms", val: lkal.Quantity{Number: "-0.00", Unit: "ms"}, wantValid: true, seedKind: 4, seedS1: "-0.00", seedS2: "ms"},
		{name: "quantity/zero_dec_radix_x", val: lkal.Quantity{Number: "0.0", Unit: "x"}, wantValid: true, seedKind: 4, seedS1: "0.0", seedS2: "x"},
		{name: "quantity/nonzero_radix_x", val: lkal.Quantity{Number: "10", Unit: "x"}, wantValid: true, seedKind: 4, seedS1: "10", seedS2: "x"},
		{name: "quantity/single_e_unit", val: lkal.Quantity{Number: "1", Unit: "e"}, wantValid: true, seedKind: 4, seedS1: "1", seedS2: "e"},
		{name: "quantity/dec_trailing_zeros", val: lkal.Quantity{Number: "1.50", Unit: "Gi"}, wantValid: true, seedKind: 4, seedS1: "1.50", seedS2: "Gi"},
		{name: "quantity/100_digits_int", val: lkal.Quantity{Number: digits100Int, Unit: "B"}, wantValid: true, seedKind: 4, seedS1: digits100Int, seedS2: "B"},
		{name: "quantity/100_digits_dec", val: lkal.Quantity{Number: digits100Dec, Unit: "ms"}, wantValid: true, seedKind: 4, seedS1: digits100Dec, seedS2: "ms"},
		{name: "quantity/empty_number", val: lkal.Quantity{Number: "", Unit: "ms"}, wantValid: false, seedKind: 4, seedS1: "", seedS2: "ms"},
		{name: "quantity/empty_unit", val: lkal.Quantity{Number: "512", Unit: ""}, wantValid: false, seedKind: 4, seedS1: "512", seedS2: ""},
		{name: "quantity/both_empty", val: lkal.Quantity{Number: "", Unit: ""}, wantValid: false, seedKind: 4, seedS1: "", seedS2: ""},
		{name: "quantity/zero_radix_x", val: lkal.Quantity{Number: "0", Unit: "x"}, wantValid: false, seedKind: 4, seedS1: "0", seedS2: "x"},
		{name: "quantity/zero_radix_X", val: lkal.Quantity{Number: "0", Unit: "X"}, wantValid: false, seedKind: 4, seedS1: "0", seedS2: "X"},
		{name: "quantity/zero_radix_b", val: lkal.Quantity{Number: "0", Unit: "b"}, wantValid: false, seedKind: 4, seedS1: "0", seedS2: "b"},
		{name: "quantity/zero_radix_B", val: lkal.Quantity{Number: "0", Unit: "B"}, wantValid: false, seedKind: 4, seedS1: "0", seedS2: "B"},
		{name: "quantity/zero_radix_o", val: lkal.Quantity{Number: "0", Unit: "o"}, wantValid: false, seedKind: 4, seedS1: "0", seedS2: "o"},
		{name: "quantity/zero_radix_O", val: lkal.Quantity{Number: "0", Unit: "O"}, wantValid: false, seedKind: 4, seedS1: "0", seedS2: "O"},
		{name: "quantity/neg_zero_radix_x", val: lkal.Quantity{Number: "-0", Unit: "x"}, wantValid: false, seedKind: 4, seedS1: "-0", seedS2: "x"},
		{name: "quantity/neg_zero_radix_B", val: lkal.Quantity{Number: "-0", Unit: "B"}, wantValid: false, seedKind: 4, seedS1: "-0", seedS2: "B"},
		{name: "quantity/zero_radix_prefix_multi", val: lkal.Quantity{Number: "0", Unit: "xms"}, wantValid: false, seedKind: 4, seedS1: "0", seedS2: "xms"},
		{name: "quantity/leading_zero", val: lkal.Quantity{Number: "01", Unit: "ms"}, wantValid: false, seedKind: 4, seedS1: "01", seedS2: "ms"},
		{name: "quantity/plus_sign", val: lkal.Quantity{Number: "+1", Unit: "ms"}, wantValid: false, seedKind: 4, seedS1: "+1", seedS2: "ms"},
		{name: "quantity/trailing_dot", val: lkal.Quantity{Number: "1.", Unit: "ms"}, wantValid: false, seedKind: 4, seedS1: "1.", seedS2: "ms"},
		{name: "quantity/leading_dot", val: lkal.Quantity{Number: ".5", Unit: "ms"}, wantValid: false, seedKind: 4, seedS1: ".5", seedS2: "ms"},
		{name: "quantity/digit_in_unit", val: lkal.Quantity{Number: "10", Unit: "m2"}, wantValid: false, seedKind: 4, seedS1: "10", seedS2: "m2"},
		{name: "quantity/underscore_in_unit", val: lkal.Quantity{Number: "10", Unit: "m_s"}, wantValid: false, seedKind: 4, seedS1: "10", seedS2: "m_s"},
		{name: "quantity/hyphen_in_unit", val: lkal.Quantity{Number: "10", Unit: "m-s"}, wantValid: false, seedKind: 4, seedS1: "10", seedS2: "m-s"},
		{name: "quantity/slash_in_unit", val: lkal.Quantity{Number: "10", Unit: "m/s"}, wantValid: false, seedKind: 4, seedS1: "10", seedS2: "m/s"},
		{name: "quantity/non_ascii_unit", val: lkal.Quantity{Number: "10", Unit: "μs"}, wantValid: false, seedKind: 4, seedS1: "10", seedS2: "μs"},
		{name: "quantity/invalid_utf8_unit", val: lkal.Quantity{Number: "10", Unit: "\xff"}, wantValid: false, seedKind: 4, seedS1: "10", seedS2: "\xff"},
		{name: "quantity/control_in_unit", val: lkal.Quantity{Number: "10", Unit: "ms\x00"}, wantValid: false, seedKind: 4, seedS1: "10", seedS2: "ms\x00"},
		{name: "quantity/101_digits_int", val: lkal.Quantity{Number: digits101Int, Unit: "B"}, wantValid: false, seedKind: 4, seedS1: digits101Int, seedS2: "B"},

		// Enum
		{name: "enum/simple", val: lkal.Enum("tcp"), wantValid: true, seedKind: 5, seedS1: "tcp"},
		{name: "enum/leading_underscore", val: lkal.Enum("_private"), wantValid: true, seedKind: 5, seedS1: "_private"},
		{name: "enum/single_upper", val: lkal.Enum("A"), wantValid: true, seedKind: 5, seedS1: "A"},
		{name: "enum/hyphen_digit_underscore", val: lkal.Enum("http-2_0"), wantValid: true, seedKind: 5, seedS1: "http-2_0"},
		{name: "enum/bool_word_true", val: lkal.Enum("true"), wantValid: true, seedKind: 5, seedS1: "true"},
		{name: "enum/bool_word_false", val: lkal.Enum("false"), wantValid: true, seedKind: 5, seedS1: "false"},
		{name: "enum/empty", val: lkal.Enum(""), wantValid: false, seedKind: 5, seedS1: ""},
		{name: "enum/starts_with_digit", val: lkal.Enum("1abc"), wantValid: false, seedKind: 5, seedS1: "1abc"},
		{name: "enum/starts_with_hyphen", val: lkal.Enum("-abc"), wantValid: false, seedKind: 5, seedS1: "-abc"},
		{name: "enum/starts_with_dot", val: lkal.Enum(".tcp"), wantValid: false, seedKind: 5, seedS1: ".tcp"},
		{name: "enum/contains_dot", val: lkal.Enum("a.b"), wantValid: false, seedKind: 5, seedS1: "a.b"},
		{name: "enum/contains_slash", val: lkal.Enum("a/b"), wantValid: false, seedKind: 5, seedS1: "a/b"},
		{name: "enum/contains_space", val: lkal.Enum("a b"), wantValid: false, seedKind: 5, seedS1: "a b"},
		{name: "enum/contains_nul", val: lkal.Enum("a\x00b"), wantValid: false, seedKind: 5, seedS1: "a\x00b"},
		{name: "enum/contains_newline", val: lkal.Enum("a\nb"), wantValid: false, seedKind: 5, seedS1: "a\nb"},
		{name: "enum/non_ascii", val: lkal.Enum("α"), wantValid: false, seedKind: 5, seedS1: "α"},
		{name: "enum/invalid_utf8", val: lkal.Enum("\xff"), wantValid: false, seedKind: 5, seedS1: "\xff"},

		// Ref
		{name: "ref/two_segments", val: lkal.Ref{"secret", "db-creds"}, wantValid: true, seedKind: 16, seedS1: "secret", seedS2: "db-creds"},
		{name: "ref/single_segment", val: lkal.Ref{"single"}, wantValid: true, seedKind: 6, seedS1: "single"},
		{name: "ref/empty_segment_valid_utf8", val: lkal.Ref{""}, wantValid: true, seedKind: 6, seedS1: ""},
		{name: "ref/special_chars", val: lkal.Ref{"a/b", "$dollar"}, wantValid: true, seedKind: 16, seedS1: "a/b", seedS2: "$dollar"},
		{name: "ref/control_chars_valid_utf8", val: lkal.Ref{"ctrl\x00\n\x7f"}, wantValid: true, seedKind: 6, seedS1: "ctrl\x00\n\x7f"},
		{name: "ref/unicode", val: lkal.Ref{"日本語", "🚀"}, wantValid: true, seedKind: 16, seedS1: "日本語", seedS2: "🚀"},
		{name: "ref/nil_slice", val: lkal.Ref(nil), wantValid: false, seedKind: 15},
		{name: "ref/empty_slice", val: lkal.Ref{}, wantValid: false, seedKind: 15},
		{name: "ref/invalid_utf8_single", val: lkal.Ref{"\xff"}, wantValid: false, seedKind: 6, seedS1: "\xff"},
		{name: "ref/invalid_utf8_second", val: lkal.Ref{"ok", "bad\xfe"}, wantValid: false, seedKind: 16, seedS1: "ok", seedS2: "bad\xfe"},
		{name: "ref/invalid_utf8_surrogate", val: lkal.Ref{"\xed\xa0\x80"}, wantValid: false, seedKind: 6, seedS1: "\xed\xa0\x80"},

		// List
		{name: "list/nil_slice", val: lkal.List(nil), wantValid: true, seedKind: 17, seedB: false},
		{name: "list/empty", val: lkal.List{}, wantValid: true, seedKind: 17, seedB: true},
		{name: "list/strings", val: lkal.List{lkal.String("a"), lkal.String("b\x00")}, wantValid: true, seedKind: 7, seedS1: "a", seedS2: "b\x00"},
		{name: "list/ints", val: lkal.List{lkal.Int(1), lkal.Int(-2)}, wantValid: true, seedKind: 18, seedN: 1},
		{name: "list/decimals_normalized", val: lkal.List{lkal.Decimal("1.00"), lkal.Decimal("-0.0")}, wantValid: true, seedKind: 8, seedS1: "1.00", seedS2: "-0.0"},
		{name: "list/bools", val: lkal.List{lkal.Bool(true), lkal.Bool(false)}, wantValid: true, seedKind: 19, seedB: true},
		{name: "list/enums", val: lkal.List{lkal.Enum("tcp"), lkal.Enum("udp")}, wantValid: true, seedKind: 10, seedS1: "tcp", seedS2: "udp"},
		{name: "list/quantities_different_units", val: lkal.List{lkal.Quantity{Number: "1", Unit: "ms"}, lkal.Quantity{Number: "-0.0", Unit: "Gi"}}, wantValid: true, seedKind: 9, seedS1: "1", seedS2: "ms"},
		{name: "list/refs", val: lkal.List{lkal.Ref{"a"}, lkal.Ref{"a", "b"}}, wantValid: true, seedKind: 11, seedS1: "a", seedS2: "b"},
		{name: "list/nil_elem", val: lkal.List{nil}, wantValid: false, seedKind: 20, seedB: false},
		{name: "list/scalar_and_nil", val: lkal.List{lkal.Int(1), nil}, wantValid: false, seedKind: 20, seedN: 1, seedB: true},
		{name: "list/mixed_int_string", val: lkal.List{lkal.Int(1), lkal.String("1")}, wantValid: false, seedKind: 12, seedN: 1, seedS1: "1", seedB: false},
		{name: "list/mixed_int_decimal", val: lkal.List{lkal.Int(1), lkal.Decimal("1.0")}, wantValid: false, seedKind: 12, seedN: 1, seedS1: "1.0", seedB: true},
		{name: "list/mixed_string_enum", val: lkal.List{lkal.String("tcp"), lkal.Enum("tcp")}, wantValid: false, seedKind: 7, seedS1: "tcp", seedS2: "tcp"},
		{name: "list/mixed_decimal_quantity", val: lkal.List{lkal.Decimal("1.0"), lkal.Quantity{Number: "1.0", Unit: "s"}}, wantValid: false, seedKind: 8, seedS1: "1.0", seedS2: "s"},
		{name: "list/nested_empty", val: lkal.List{lkal.List{}}, wantValid: false, seedKind: 13, seedB: false},
		{name: "list/nested_nonempty", val: lkal.List{lkal.List{lkal.String("x")}}, wantValid: false, seedKind: 13, seedS1: "x", seedB: true},
		{name: "list/scalar_and_nested_list", val: lkal.List{lkal.Int(1), lkal.List{lkal.Int(2)}}, wantValid: false, seedKind: 13, seedN: 1, seedB: true},
		{name: "list/empty_record_elem", val: lkal.List{lkal.Record{}}, wantValid: false, seedKind: 21, seedB: false},
		{name: "list/nonempty_record_elem", val: lkal.List{lkal.Record{Fields: []lkal.Field{{Key: "k", Value: lkal.Int(1)}}}}, wantValid: false, seedKind: 21, seedS1: "k", seedB: true},
		{name: "list/invalid_string_elem", val: lkal.List{lkal.String("ok"), lkal.String("\xff")}, wantValid: false, seedKind: 7, seedS1: "ok", seedS2: "\xff"},
		{name: "list/invalid_decimal_elem", val: lkal.List{lkal.Decimal("1.0"), lkal.Decimal("1")}, wantValid: false, seedKind: 8, seedS1: "1.0", seedS2: "1"},
		{name: "list/invalid_enum_elem", val: lkal.List{lkal.Enum("ok"), lkal.Enum("1bad")}, wantValid: false, seedKind: 10, seedS1: "ok", seedS2: "1bad"},
		{name: "list/invalid_ref_elem", val: lkal.List{lkal.Ref{"ok"}, lkal.Ref{}}, wantValid: false, seedKind: 11, seedS1: "ok", seedS2: "\xff"},
		{name: "list/invalid_quantity_elem", val: lkal.List{lkal.Quantity{Number: "1", Unit: "s"}, lkal.Quantity{Number: "0", Unit: "x"}}, wantValid: false, seedKind: 9, seedS1: "0", seedS2: "x"},
	}
}

func newScratchLKALFile(t testing.TB) *lkal.File {
	t.Helper()
	f, err := lkal.Parse("drt.lkal", []byte("@lkal \"0.1\"\n"))
	if err != nil {
		t.Fatalf("lkal.Parse failed: %v", err)
	}
	return f
}

func assertLeafAgreesWithLKAL(t testing.TB, scratch *lkal.File, v lkal.Value) (lkal.Value, bool) {
	t.Helper()

	norm, reason := model.ValidateAndNormalizeLeaf(v)
	hint := lkal.ValueHint(v)
	kisageOK := reason == ""
	lkalOK := hint == ""
	if kisageOK != lkalOK {
		t.Fatalf("disagreement for %#v: kisage reason=%q, lkal.ValueHint=%q", v, reason, hint)
	}

	if !kisageOK {
		if norm != nil {
			t.Fatalf("expected nil normalized value on rejection for %#v, got %#v", v, norm)
		}
		return nil, false
	}

	// Normalized leaf must itself be accepted by LKAL and idempotent under kisage.
	if normHint := lkal.ValueHint(norm); normHint != "" {
		t.Fatalf("normalized value %#v (from %#v) rejected by lkal.ValueHint: %q", norm, v, normHint)
	}
	norm2, reason2 := model.ValidateAndNormalizeLeaf(norm)
	if reason2 != "" {
		t.Fatalf("normalized value %#v (from %#v) rejected by ValidateAndNormalizeLeaf: %q", norm, v, reason2)
	}
	if !lkal.Equal(norm, norm2) {
		t.Fatalf("normalization not idempotent for %#v: first=%#v second=%#v", v, norm, norm2)
	}

	// Compare kisage's normalized leaf against LKAL's own normalization via File.Set + File.Get.
	if err := scratch.Set("v", v); err != nil {
		t.Fatalf("lkal.File.Set(%#v) failed despite ValueHint accepting: %v", v, err)
	}
	lkalNorm, err := scratch.Get("v")
	if err != nil {
		t.Fatalf("lkal.File.Get failed after Set(%#v): %v", v, err)
	}
	if !lkal.Equal(norm, lkalNorm) {
		t.Fatalf("normalized value mismatch for %#v: kisage=%#v, lkal=%#v", v, norm, lkalNorm)
	}

	return norm, true
}

func TestValidateLeafAgreesWithLKALValueHint(t *testing.T) {
	scratch := newScratchLKALFile(t)
	for _, tc := range leafDRTCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := assertLeafAgreesWithLKAL(t, scratch, tc.val)
			if ok != tc.wantValid {
				t.Fatalf("unexpected validity for %#v: got %v, want %v", tc.val, ok, tc.wantValid)
			}
		})
	}
}

func TestValidateLeafRejectsRecordWhileValueHintAccepts(t *testing.T) {
	// Documented intentional difference: kisage only accepts leaf values (scalars
	// and homogeneous scalar lists) and rejects lkal.Record, whereas lkal.ValueHint
	// accepts structurally valid Records up to LKAL's maxBlockDepth (1000).
	acceptedByLKAL := []struct {
		name string
		rec  lkal.Record
	}{
		{
			name: "empty_record",
			rec:  lkal.Record{},
		},
		{
			name: "nonempty_record",
			rec: lkal.Record{
				Fields: []lkal.Field{
					{Key: "host", Value: lkal.String("localhost")},
					{Key: "port", Value: lkal.Int(8080)},
				},
			},
		},
		{
			name: "nested_record_at_lkal_max_depth",
			rec:  nestedRecord(1000),
		},
	}

	for _, tc := range acceptedByLKAL {
		t.Run(tc.name, func(t *testing.T) {
			norm, reason := model.ValidateAndNormalizeLeaf(tc.rec)
			if reason == "" || norm != nil {
				t.Fatalf("expected ValidateAndNormalizeLeaf to reject Record, got norm=%#v reason=%q", norm, reason)
			}
			if hint := lkal.ValueHint(tc.rec); hint != "" {
				t.Fatalf("expected lkal.ValueHint to accept Record, got %q", hint)
			}
		})
	}

	// Records that violate LKAL's own Record rules (reserved key, duplicate key,
	// or depth exceeding 1000) are rejected by both.
	rejectedByBoth := []struct {
		name string
		rec  lkal.Record
	}{
		{
			name: "reserved_dollar_key",
			rec: lkal.Record{
				Fields: []lkal.Field{{Key: "$bad", Value: lkal.Int(1)}},
			},
		},
		{
			name: "duplicate_key",
			rec: lkal.Record{
				Fields: []lkal.Field{
					{Key: "dup", Value: lkal.Int(1)},
					{Key: "dup", Value: lkal.Int(2)},
				},
			},
		},
		{
			name: "nested_record_over_lkal_max_depth",
			rec:  nestedRecord(1001),
		},
	}

	for _, tc := range rejectedByBoth {
		t.Run(tc.name, func(t *testing.T) {
			if _, reason := model.ValidateAndNormalizeLeaf(tc.rec); reason == "" {
				t.Fatalf("expected ValidateAndNormalizeLeaf to reject Record")
			}
			if hint := lkal.ValueHint(tc.rec); hint == "" {
				t.Fatalf("expected lkal.ValueHint to reject invalid Record")
			}
		})
	}
}

func nestedRecord(depth int) lkal.Record {
	rec := lkal.Record{}
	for range depth {
		rec = lkal.Record{
			Fields: []lkal.Field{{Key: "n", Value: rec}},
		}
	}
	return rec
}

func buildFuzzLeaf(kind uint8, s1, s2 string, n int64, b bool) lkal.Value {
	switch kind % 22 {
	case 0:
		return lkal.String(s1)
	case 1:
		return lkal.Int(n)
	case 2:
		return lkal.Bool(b)
	case 3:
		return lkal.Decimal(s1)
	case 4:
		return lkal.Quantity{Number: s1, Unit: s2}
	case 5:
		return lkal.Enum(s1)
	case 6:
		return lkal.Ref{s1}
	case 7:
		return lkal.List{lkal.String(s1), lkal.String(s2)}
	case 8:
		return lkal.List{lkal.Decimal(s1), lkal.Decimal(s2)}
	case 9:
		return lkal.List{
			lkal.Quantity{Number: s1, Unit: s2},
			lkal.Quantity{Number: s2, Unit: s1},
		}
	case 10:
		return lkal.List{lkal.Enum(s1), lkal.Enum(s2)}
	case 11:
		return lkal.List{lkal.Ref{s1}, lkal.Ref{s1, s2}}
	case 12:
		if b {
			return lkal.List{lkal.Int(n), lkal.Decimal(s1)}
		}
		return lkal.List{lkal.Int(n), lkal.String(s1)}
	case 13:
		if b {
			return lkal.List{lkal.List{lkal.String(s1)}}
		}
		return lkal.List{lkal.List{}}
	case 14:
		return nil
	case 15:
		if b {
			return lkal.Ref{}
		}
		return lkal.Ref(nil)
	case 16:
		return lkal.Ref{s1, s2}
	case 17:
		if b {
			return lkal.List{}
		}
		return lkal.List(nil)
	case 18:
		return lkal.List{lkal.Int(n), lkal.Int(^n)}
	case 19:
		return lkal.List{lkal.Bool(b), lkal.Bool(!b)}
	case 20:
		if b {
			return lkal.List{lkal.Int(n), nil}
		}
		return lkal.List{nil}
	default: // 21
		if b {
			return lkal.List{lkal.Record{Fields: []lkal.Field{{Key: s1, Value: lkal.String(s2)}}}}
		}
		return lkal.List{lkal.Record{}}
	}
}

func FuzzValidateLeafAgreesWithLKAL(f *testing.F) {
	for _, tc := range leafDRTCases() {
		f.Add(tc.seedKind, tc.seedS1, tc.seedS2, tc.seedN, tc.seedB)
	}

	f.Fuzz(func(t *testing.T, kind uint8, s1, s2 string, n int64, b bool) {
		v := buildFuzzLeaf(kind, s1, s2, n, b)
		scratch := newScratchLKALFile(t)
		assertLeafAgreesWithLKAL(t, scratch, v)
	})
}
