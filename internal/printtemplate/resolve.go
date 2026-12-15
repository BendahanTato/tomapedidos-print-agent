package printtemplate

import (
	"math"
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

var variablePattern = regexp.MustCompile(`\{\{([a-zA-Z0-9_.]+)\}\}`)

func defaultStyle() Style {
	return Style{Align: "left", Bold: false, Underline: false, Width: 1, Height: 1}
}

func mergeStyle(base Style, overrides *Style) Style {
	if overrides == nil {
		return base
	}
	return *overrides
}

func getVariable(data Data, path string) (any, bool) {
	switch path {
	case "business.name":
		return data.Business.Name, true
	case "business.legal_name":
		return data.Business.LegalName, true
	case "business.tax_id":
		return data.Business.TaxID, true
	case "business.address":
		return data.Business.Address, true
	case "business.phone":
		return data.Business.Phone, true
	case "branch.name":
		return data.Branch.Name, true
	case "order.number":
		return float64(data.Order.Number), true
	case "order.created_at":
		return data.Order.CreatedAt, true
	case "order.delivery_method":
		return data.Order.DeliveryMethod, true
	case "order.notes":
		return data.Order.Notes, true
	case "order.payment_method":
		return data.Order.PaymentMethod, true
	case "customer.name":
		return data.Customer.Name, true
	case "customer.phone":
		return data.Customer.Phone, true
	case "customer.address":
		return data.Customer.Address, true
	case "totals.subtotal":
		return data.Totals.Subtotal, true
	case "totals.delivery_fee":
		return data.Totals.DeliveryFee, true
	case "totals.discount":
		return data.Totals.Discount, true
	case "totals.total":
		return data.Totals.Total, true
	case "payment.id":
		return data.Payment.ID, true
	case "payment.method":
		return data.Payment.Method, true
	case "payment.status":
		return data.Payment.Status, true
	case "payment.amount":
		return data.Payment.Amount, true
	case "cash_session.opened_at":
		return data.CashSession.OpenedAt, true
	case "cash_session.closed_at":
		return data.CashSession.ClosedAt, true
	case "cash_session.opening_amount":
		return data.CashSession.OpeningAmount, true
	case "cash_session.expected_amount":
		return data.CashSession.ExpectedAmount, true
	case "cash_session.actual_amount":
		return data.CashSession.ActualAmount, true
	case "cash_session.difference":
		return data.CashSession.Difference, true
	case "cash_session.notes":
		return data.CashSession.Notes, true
	case "tracking.url":
		return data.Tracking.URL, true
	default:
		return nil, false
	}
}

func formatMoney(value float64) string {
	return "$ " + strconvFormatInt64(int64(math.Round(value)))
}

func strconvFormatInt64(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var buf [24]byte
	i := len(buf)
	for value > 0 {
		i--
		buf[i] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func formatDate(value string) string {
	if len(value) >= 16 {
		return value[0:10] + " " + value[11:16]
	}
	return value
}

func endsWithAny(value string, suffixes ...string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(value, suffix) {
			return true
		}
	}
	return false
}

func formatValue(field string, value any) string {
	switch typed := value.(type) {
	case float64:
		if endsWithAny(field, "amount", "total", "fee", "discount", "difference", "price") {
			return formatMoney(typed)
		}
		return strconvFormatInt64(int64(math.Round(typed)))
	case string:
		if endsWithAny(field, "created_at", "opened_at", "closed_at", "paid_at") {
			return formatDate(typed)
		}
		return typed
	default:
		return ""
	}
}

func normalizeText(value string) string {
	value = norm.NFC.String(value)
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\t", " ")
	var builder strings.Builder
	for _, r := range value {
		if r == '\n' || r >= ' ' && r != 0x7f {
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

func substituteVariables(content string, data Data) string {
	normalized := normalizeText(content)
	return variablePattern.ReplaceAllStringFunc(normalized, func(match string) string {
		path := variablePattern.FindStringSubmatch(match)[1]
		value, ok := getVariable(data, path)
		if !ok || value == nil || value == "" {
			return ""
		}
		return formatValue(path, value)
	})
}

func numericValue(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case string:
		var result float64
		for _, r := range typed {
			if r < '0' || r > '9' {
				return 0
			}
			result = result*10 + float64(r-'0')
		}
		return result
	default:
		return 0
	}
}

func whenMatches(when *When, data Data) bool {
	if when == nil {
		return true
	}
	value, ok := getVariable(data, when.Path)
	present := ok && value != nil && value != ""
	switch when.Op {
	case "present":
		return present
	case "absent":
		return !present
	case "eq":
		return fmtAny(value) == fmtAny(when.Value)
	case "neq":
		return fmtAny(value) != fmtAny(when.Value)
	case "gt":
		return numericValue(value) > numericValue(when.Value)
	case "gte":
		return numericValue(value) >= numericValue(when.Value)
	case "lt":
		return numericValue(value) < numericValue(when.Value)
	case "lte":
		return numericValue(value) <= numericValue(when.Value)
	case "in":
		items, ok := when.Value.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			if fmtAny(item) == fmtAny(value) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func fmtAny(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconvFormatInt64(int64(math.Round(typed)))
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case nil:
		return ""
	default:
		return ""
	}
}

func codePoints(value string) []rune {
	return []rune(value)
}

func wrapText(text string, columns int, width int) []string {
	limit := columns / width
	if limit < 1 {
		limit = 1
	}
	lines := make([]string, 0)
	for _, rawLine := range strings.Split(normalizeText(text), "\n") {
		if rawLine == "" {
			lines = append(lines, "")
			continue
		}
		current := ""
		for _, word := range strings.Split(rawLine, " ") {
			candidate := word
			if current != "" {
				candidate = current + " " + word
			}
			if len(codePoints(candidate)) <= limit {
				current = candidate
				continue
			}
			if current != "" {
				lines = append(lines, current)
			}
			points := codePoints(word)
			for i := 0; i < len(points); i += limit {
				end := i + limit
				if end > len(points) {
					end = len(points)
				}
				lines = append(lines, string(points[i:end]))
			}
			current = ""
		}
		if current != "" || len(lines) == 0 {
			lines = append(lines, current)
		}
	}
	return lines
}

func formatColumns(left string, right string, columns int) string {
	leftRunes, rightRunes := codePoints(left), codePoints(right)
	if len(rightRunes) >= columns {
		return string(rightRunes[:columns])
	}
	available := columns - len(rightRunes) - 1
	if available < 0 {
		available = 0
	}
	if len(leftRunes) > available {
		if available > 1 {
			leftRunes = append(append([]rune{}, leftRunes[:available-1]...), '…')
		} else {
			leftRunes = leftRunes[:available]
		}
	}
	spaces := columns - len(leftRunes) - len(rightRunes)
	if spaces < 1 {
		spaces = 1
	}
	return string(leftRunes) + strings.Repeat(" ", spaces) + string(rightRunes)
}
