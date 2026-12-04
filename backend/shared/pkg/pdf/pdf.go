package pdf

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/go-pdf/fpdf"
	qrcode "github.com/skip2/go-qrcode"
)

// InvoiceLine représente une ligne du tableau
type InvoiceLine struct {
	Name      string
	Quantity  int
	UnitPrice float64
	Total     float64
}

// InvoiceData contient toutes les infos nécessaires
type InvoiceData struct {
	Title         string
	ShopName      string
	ShopAddress   string
	InvoiceNumber string
	OrderNumber   string
	Date          string
	ClientName    string
	PaymentMethod string // "store" ou "mvola", etc.
	IsPickup      bool
	Address       string
	Lines         []InvoiceLine
	Total         float64
}

// GenerateInvoice génère un PDF professionnel.
func GenerateInvoice(data InvoiceData) []byte {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.AddPage()
	pdf.SetMargins(15, 15, 15)
	tr := pdf.UnicodeTranslatorFromDescriptor("")

	// ================= HEADER BAND =================
	// Bandeau Cyan en haut
	pdf.SetFillColor(6, 182, 212) // Cyan-500
	pdf.Rect(0, 0, 210, 8, "F")

	// ================= TITRE =================
	pdf.SetY(20)
	pdf.SetFont("Helvetica", "B", 28)
	pdf.SetTextColor(15, 23, 42) // Slate-900
	pdf.CellFormat(120, 15, tr(data.Title), "", 0, "L", false, 0, "")

	pdf.SetFont("Helvetica", "B", 22)
	pdf.SetTextColor(6, 182, 212) // Cyan
	pdf.CellFormat(60, 15, "FACTURE", "", 1, "R", false, 0, "")

	// ================= INFOS ENTREPRISE (Gauche) =================
	pdf.SetY(40)
	pdf.SetFont("Helvetica", "B", 11)
	pdf.SetTextColor(50, 50, 50)
	pdf.CellFormat(100, 6, tr(data.ShopName), "", 1, "L", false, 0, "")
	
	pdf.SetFont("Helvetica", "", 9)
	pdf.SetTextColor(100, 100, 100)
	pdf.CellFormat(100, 5, tr(data.ShopAddress), "", 1, "L", false, 0, "")
	pdf.CellFormat(100, 5, tr("contact@lami.mg | www.lami.mg"), "", 1, "L", false, 0, "")

	// ================= DETAILS FACTURE (Droite) =================
	pdf.SetY(40)
	pdf.SetX(120)
	pdf.SetFont("Helvetica", "B", 9)
	pdf.SetTextColor(50, 50, 50)
	pdf.CellFormat(75, 5, tr(fmt.Sprintf("Facture N° : %s", data.InvoiceNumber)), "", 1, "R", false, 0, "")
	pdf.SetX(120)
	pdf.CellFormat(75, 5, tr(fmt.Sprintf("Commande N° : %s", data.OrderNumber)), "", 1, "R", false, 0, "")
	pdf.SetX(120)
	pdf.SetFont("Helvetica", "", 9)
	pdf.CellFormat(75, 5, tr(fmt.Sprintf("Date : %s", data.Date)), "", 1, "R", false, 0, "")

	// ================= BLOC CLIENT / LIVRAISON =================
	pdf.SetY(65)
	pdf.SetFillColor(248, 250, 252) // Slate-50
	pdf.SetDrawColor(226, 232, 240) // Slate-200
	pdf.RoundedRect(15, 65, 180, 30, 3, "1234", "DF")
	
	pdf.SetY(70)
	pdf.SetX(20)
	pdf.SetFont("Helvetica", "B", 9)
	pdf.SetTextColor(15, 23, 42)
	pdf.CellFormat(50, 5, "FACTURE A :", "", 0, "L", false, 0, "")
	pdf.CellFormat(50, 5, "LIVRAISON :", "", 1, "L", false, 0, "")
	
	pdf.SetX(20)
	pdf.SetFont("Helvetica", "", 9)
	pdf.SetTextColor(71, 85, 105)
	// On limite la longueur du nom si besoin
	clientName := data.ClientName
	if clientName == "" { clientName = "Client L'AMI" }
	pdf.CellFormat(50, 5, tr(clientName), "", 0, "L", false, 0, "")

	deliveryMode := "Livraison à domicile"
	if data.IsPickup { deliveryMode = "Retrait en boutique (Toamasina)" }
	pdf.CellFormat(100, 5, tr(deliveryMode), "", 1, "L", false, 0, "")

	pdf.SetX(20)
	pdf.CellFormat(50, 5, "", "", 0, "L", false, 0, "")
	if !data.IsPickup && data.Address != "" {
		pdf.CellFormat(100, 5, tr(data.Address), "", 1, "L", false, 0, "")
	}

	// ================= TABLEAU DES ARTICLES =================
	pdf.SetY(105)
	pdf.SetFont("Helvetica", "B", 10)
	
	// Header
	pdf.SetFillColor(241, 245, 249) // Slate-100
	pdf.SetTextColor(15, 23, 42)
	pdf.SetDrawColor(203, 213, 225)
	pdf.SetLineWidth(0.3)

	pdf.CellFormat(90, 10, " Désignation", "B", 0, "L", true, 0, "")
	pdf.CellFormat(20, 10, "Qté", "B", 0, "C", true, 0, "")
	pdf.CellFormat(35, 10, "Prix Unitaire", "B", 0, "R", true, 0, "")
	pdf.CellFormat(35, 10, "Total", "B", 1, "R", true, 0, "")

	// Lignes
	pdf.SetFont("Helvetica", "", 9)
	pdf.SetTextColor(71, 85, 105)

	for _, ln := range data.Lines {
		pdf.CellFormat(90, 8, " "+tr(truncate(ln.Name, 50)), "B", 0, "L", false, 0, "")
		pdf.CellFormat(20, 8, tr(fmt.Sprintf("%d", ln.Quantity)), "B", 0, "C", false, 0, "")
		pdf.CellFormat(35, 8, tr(fmtPrice(ln.UnitPrice)), "B", 0, "R", false, 0, "")
		pdf.CellFormat(35, 8, tr(fmtPrice(ln.Total)), "B", 1, "R", false, 0, "")
	}

	// ================= TOTAL & PAIEMENT =================
	pdf.SetY(pdf.GetY() + 10)
	
	// Mode de paiement (Gauche)
	pdf.SetFont("Helvetica", "B", 9)
	pdf.SetTextColor(100, 100, 100)
	pdf.CellFormat(90, 10, "Mode de paiement :", "", 0, "L", false, 0, "")
	
	paymentLabel := "Mobile Money"
	if data.PaymentMethod == "store" { paymentLabel = "Espèces (Paiement en boutique)" }
	
	pdf.SetFont("Helvetica", "", 9)
	pdf.SetTextColor(50, 50, 50)
	pdf.CellFormat(90, 10, tr(paymentLabel), "", 1, "L", false, 0, "")

	// Total (Droite)
	pdf.SetY(pdf.GetY() - 10)
	pdf.SetX(120)
	pdf.SetFont("Helvetica", "B", 12)
	pdf.SetTextColor(15, 23, 42)
	pdf.CellFormat(35, 10, "TOTAL :", "", 0, "R", false, 0, "")
	
	pdf.SetTextColor(6, 182, 212)
	pdf.SetFont("Helvetica", "B", 16)
	pdf.CellFormat(40, 10, tr(fmtPrice(data.Total)), "", 1, "R", false, 0, "")

	// ================= QR CODE =================
	qrURL := fmt.Sprintf("https://lami.mg/orders/%s", data.OrderNumber)
	qrBytes, _ := qrcode.Encode(qrURL, qrcode.Medium, 256)
	pdf.RegisterImageOptionsReader("qr", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(qrBytes))
	pdf.ImageOptions("qr", 15, pdf.GetY() + 10, 30, 30, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
	
	pdf.SetY(pdf.GetY() + 20)
	pdf.SetX(50)
	pdf.SetFont("Helvetica", "I", 8)
	pdf.SetTextColor(148, 163, 184)
	pdf.CellFormat(60, 5, "Scannez pour suivre votre commande", "", 0, "L", false, 0, "")

	// ================= FOOTER =================
	pdf.SetY(-25)
	pdf.SetFont("Helvetica", "I", 8)
	pdf.SetTextColor(148, 163, 184)
	pdf.CellFormat(0, 5, tr("Merci de votre confiance !"), "", 1, "C", false, 0, "")
	pdf.CellFormat(0, 5, tr("L'AMI - Toamasina, Madagascar - www.lami.mg"), "", 1, "C", false, 0, "")

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		fmt.Println("Erreur PDF:", err)
	}
	return buf.Bytes()
}

func truncate(s string, n int) string {
	if len(s) <= n { return s }
	return s[:n-1] + "."
}

func fmtPrice(v float64) string {
	return strings.ReplaceAll(fmt.Sprintf("%.0f Ar", v), ",", " ")
}
