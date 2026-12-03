package pdf

import (
	"bytes"
	"fmt"

	"github.com/go-pdf/fpdf"
	qrcode "github.com/skip2/go-qrcode"
)

// SimpleInvoice génère un PDF professionnel avec tableau, couleurs et QR Code.
func SimpleInvoice(title, shop, invNo, orderNo, date string, lines [][3]string, total string) []byte {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.AddPage()
	pdf.SetMargins(15, 15, 15)
	// Traduction pour les accents français
	tr := pdf.UnicodeTranslatorFromDescriptor("")

	// ================= HEADER =================
	// Titre L'AMI (Style Logo)
	pdf.SetFont("Helvetica", "B", 26)
	pdf.SetTextColor(15, 23, 42) // Bleu foncé (slate-900)
	pdf.CellFormat(100, 15, tr(title), "", 0, "L", false, 0, "")

	// Titre FACTURE (Cyan)
	pdf.SetFont("Helvetica", "B", 22)
	pdf.SetTextColor(6, 182, 212) // Cyan-500
	pdf.CellFormat(80, 15, "FACTURE", "", 1, "R", false, 0, "")

	// Ligne séparatrice
	pdf.SetDrawColor(6, 182, 212)
	pdf.SetLineWidth(1)
	pdf.Line(15, 30, 195, 30)

	// ================= INFOS ENTREPRISE =================
	pdf.SetY(35)
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(50, 50, 50)
	pdf.CellFormat(100, 6, tr("L'AMI - Assistance & Maintenance"), "", 1, "L", false, 0, "")
	
	pdf.SetFont("Helvetica", "", 9)
	pdf.SetTextColor(100, 100, 100)
	pdf.CellFormat(100, 5, tr("Toamasina, Madagascar"), "", 1, "L", false, 0, "")
	pdf.CellFormat(100, 5, tr("contact@lami.mg | +261 20 xx xx xx"), "", 1, "L", false, 0, "")

	// ================= DETAILS FACTURE (Droite) =================
	pdf.SetY(35)
	pdf.SetX(120)
	pdf.SetFont("Helvetica", "", 9)
	pdf.SetTextColor(50, 50, 50)
	pdf.CellFormat(75, 5, tr(fmt.Sprintf("Facture N° : %s", invNo)), "", 1, "R", false, 0, "")
	pdf.SetX(120)
	pdf.CellFormat(75, 5, tr(fmt.Sprintf("Commande N° : %s", orderNo)), "", 1, "R", false, 0, "")
	pdf.SetX(120)
	pdf.CellFormat(75, 5, tr(fmt.Sprintf("Date : %s", date)), "", 1, "R", false, 0, "")

	// ================= QR CODE =================
	// Génère un QR Code pointant vers le suivi de commande
	qrURL := fmt.Sprintf("https://lami.mg/orders/%s", orderNo)
	qrBytes, _ := qrcode.Encode(qrURL, qrcode.Medium, 256)
	pdf.RegisterImageOptionsReader("qr", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(qrBytes))
	// Place le QR Code en bas à droite
	pdf.ImageOptions("qr", 165, 65, 30, 30, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")

	// ================= TABLEAU DES ARTICLES =================
	pdf.SetY(70)
	pdf.SetFont("Helvetica", "B", 10)
	
	// Header du tableau
	pdf.SetFillColor(241, 245, 249) // Gris clair (slate-100)
	pdf.SetTextColor(15, 23, 42)    // Bleu foncé
	pdf.SetDrawColor(226, 232, 240) // Bordure grise
	pdf.SetLineWidth(0.2)

	pdf.CellFormat(100, 8, " Désignation", "B", 0, "L", true, 0, "")
	pdf.CellFormat(20, 8, "Qté", "B", 0, "C", true, 0, "")
	pdf.CellFormat(35, 8, "Prix Unitaire", "B", 0, "R", true, 0, "")
	pdf.CellFormat(35, 8, "Total", "B", 1, "R", true, 0, "")

	// Lignes du tableau
	pdf.SetFont("Helvetica", "", 9)
	pdf.SetTextColor(71, 85, 105) // Gris moyen

	for _, ln := range lines {
		pdf.CellFormat(100, 8, " "+tr(truncate(ln[0], 50)), "B", 0, "L", false, 0, "")
		pdf.CellFormat(20, 8, tr(ln[1]), "B", 0, "C", false, 0, "")
		// On simule le prix unitaire en divisant le total par la quantité si on a la qte
		pdf.CellFormat(35, 8, "-", "B", 0, "R", false, 0, "") 
		pdf.CellFormat(35, 8, tr(ln[2]), "B", 1, "R", false, 0, "")
	}

	// ================= TOTAL =================
	pdf.SetY(pdf.GetY() + 10)
	pdf.SetFont("Helvetica", "B", 12)
	pdf.SetTextColor(15, 23, 42)
	pdf.SetX(120)
	pdf.CellFormat(35, 10, "TOTAL :", "", 0, "R", false, 0, "")
	
	pdf.SetTextColor(6, 182, 212) // Cyan
	pdf.SetFont("Helvetica", "B", 14)
	pdf.CellFormat(35, 10, tr(total), "", 1, "R", false, 0, "")

	// ================= FOOTER =================
	pdf.SetY(-30)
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

// truncate coupe une chaine trop longue
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "."
}
