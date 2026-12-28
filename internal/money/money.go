// Package money converts between amounts people write and the API's integers.
package money

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// decimals of a currency (ISO 4217, the same list as in Slatewipe): 39.99
// euros are 3999, but 500 yen are 500.
func decimals(currency string) int {
	switch currency {
	case "BIF", "CLP", "DJF", "GNF", "IQD", "ISK", "JPY", "KMF", "KRW", "PYG", "RWF",
		"UGX", "UYI", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0
	case "BHD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3
	}
	return 2
}

func Format(amount int64, currency string) string {
	return number(amount, currency) + " " + currency
}

func number(amount int64, currency string) string {
	d := decimals(currency)
	digits := fmt.Sprintf("%0*d", d+1, amount)
	if d == 0 {
		return digits
	}
	return digits[:len(digits)-d] + "." + digits[len(digits)-d:]
}

// Parse reads "84.60", "84,60" or "84". It refuses other numbers of decimals:
// "1.234" euros are one thousand for some people and one for others.
func Parse(s, currency string) (int64, error) {
	whole, fraction, hasFraction := strings.Cut(strings.Replace(strings.TrimSpace(s), ",", ".", 1), ".")
	d := decimals(currency)
	if !hasFraction {
		fraction = strings.Repeat("0", d)
	}
	for _, r := range whole + fraction {
		if r < '0' || r > '9' {
			return 0, errors.New("use only digits and one decimal point")
		}
	}
	if whole == "" || len(fraction) != d || hasFraction && d == 0 {
		return 0, fmt.Errorf("write the amount like %s", number(84600, currency))
	}
	n, err := strconv.ParseInt(whole+fraction, 10, 64)
	if err != nil || n == 0 || n > 1<<40 { // the limit of the API
		return 0, errors.New("the amount must be more than zero and not huge")
	}
	return n, nil
}
