package main

import (
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"html"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"time"
)

func kr(v float64) string {
	n := int64(v + 0.5)
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteRune(' ')
		}
		b.WriteRune(c)
	}
	return b.String() + " kr"
}

func eventLine(e Event) (title, body string) {
	l := e.Listing
	if e.Kind == "drop" {
		title = fmt.Sprintf("Price cut %.0f%%: %s", l.DropPct, l.Title)
		body = fmt.Sprintf("%s → %s · %s", kr(l.DropFrom), kr(l.Price), l.Location)
	} else {
		title = fmt.Sprintf("%.0f%% below typical: %s", l.BelowPct, l.Title)
		body = fmt.Sprintf("%s (typical %s) · %s", kr(l.Price), kr(l.Typical), l.Location)
	}
	return
}

func emailHTML(events []Event) string {
	var b strings.Builder
	b.WriteString(`<div style="font-family:Segoe UI,Arial,sans-serif;font-size:14px;color:#222">`)
	b.WriteString(fmt.Sprintf(`<p>Kuppjeger found %d new %s on FINN:</p>`, len(events), plural(len(events), "find", "finds")))
	for _, e := range events {
		l := e.Listing
		title, body := eventLine(e)
		b.WriteString(`<table style="border-collapse:collapse;margin:0 0 14px 0"><tr>`)
		if l.Image != "" {
			b.WriteString(fmt.Sprintf(`<td style="padding-right:12px;vertical-align:top"><img src="%s" width="120" style="border-radius:6px"></td>`, html.EscapeString(l.Image)))
		}
		b.WriteString(`<td style="vertical-align:top">`)
		b.WriteString(fmt.Sprintf(`<a href="%s" style="font-weight:600;color:#0063fb">%s</a><br>`, html.EscapeString(l.URL), html.EscapeString(title)))
		b.WriteString(html.EscapeString(body) + "<br>")
		extra := "Search: " + e.Search
		if l.Year > 0 {
			extra += fmt.Sprintf(" · %d", l.Year)
		}
		if l.Mileage > 0 {
			extra += fmt.Sprintf(" · %s km", strings.TrimSuffix(kr(float64(l.Mileage)), " kr"))
		}
		if l.Seller != "" {
			extra += " · " + l.Seller
		}
		b.WriteString(`<span style="color:#666">` + html.EscapeString(extra) + `</span>`)
		if l.BelowPct >= 60 {
			b.WriteString(`<br><span style="color:#b45309">Unusually cheap: check the ad carefully before paying.</span>`)
		}
		b.WriteString(`</td></tr></table>`)
	}
	b.WriteString(`<p style="color:#888;font-size:12px">Sent by Kuppjeger on your PC.</p></div>`)
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func sendEmail(c EmailConfig, subject, htmlBody string) error {
	if c.Host == "" || c.To == "" {
		return fmt.Errorf("email server and recipient must be filled in")
	}
	from := c.From
	if from == "" {
		from = c.User
	}
	var to []string
	for _, t := range strings.Split(c.To, ",") {
		if t = strings.TrimSpace(t); t != "" {
			to = append(to, t)
		}
	}
	port := c.Port
	if port == 0 {
		port = 587
	}
	addr := net.JoinHostPort(c.Host, fmt.Sprint(port))

	var msg strings.Builder
	msg.WriteString("From: " + from + "\r\n")
	msg.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	msg.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", subject) + "\r\n")
	msg.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	msg.WriteString("MIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(htmlBody))
	for len(enc) > 76 {
		msg.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	msg.WriteString(enc + "\r\n")

	tlsCfg := &tls.Config{ServerName: c.Host}
	var cl *smtp.Client
	var err error
	if port == 465 {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 20 * time.Second}, "tcp", addr, tlsCfg)
		if err != nil {
			return err
		}
		cl, err = smtp.NewClient(conn, c.Host)
		if err != nil {
			return err
		}
	} else {
		conn, err := net.DialTimeout("tcp", addr, 20*time.Second)
		if err != nil {
			return err
		}
		cl, err = smtp.NewClient(conn, c.Host)
		if err != nil {
			return err
		}
		if ok, _ := cl.Extension("STARTTLS"); ok {
			if err := cl.StartTLS(tlsCfg); err != nil {
				cl.Close()
				return err
			}
		}
	}
	defer cl.Close()
	if c.User != "" {
		if err = cl.Auth(smtp.PlainAuth("", c.User, c.Pass, c.Host)); err != nil {
			return fmt.Errorf("login to email server failed: %v", err)
		}
	}
	if err = cl.Mail(from); err != nil {
		return err
	}
	for _, t := range to {
		if err = cl.Rcpt(t); err != nil {
			return err
		}
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err = w.Write([]byte(msg.String())); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}
