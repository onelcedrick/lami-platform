package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	shareddomain "github.com/lami-platform/shared/domain"
	"github.com/lami-platform/shared/pkg/events"
	"github.com/lami-platform/shared/pkg/pdf"
	"github.com/lami-platform/services/order/internal/domain"
	redisclient "github.com/lami-platform/shared/pkg/redis"
)

type EventPublisher interface {
	Publish(ctx context.Context, routingKey string, payload any) error
}

// CatalogPricer charge prix officiels + promos actives (source de vérité serveur)
type CatalogPricer interface {
	GetProduct(ctx context.Context, productID string) (*shareddomain.Product, error)
	ListActiveDiscounts(ctx context.Context) ([]shareddomain.Discount, error)
}

type OrderService struct {
	orderRepo domain.OrderRepository
	publisher EventPublisher // optional — nil = no events
	catalog   CatalogPricer  // optional — si nil, refus des commandes (fail-closed)
	redis         *redisclient.Client
}

func NewOrderService(orderRepo domain.OrderRepository, publisher EventPublisher, catalog CatalogPricer, redis *redisclient.Client) *OrderService {
	return &OrderService{
		redis:         redis,orderRepo: orderRepo, publisher: publisher, catalog: catalog}
}

func (s *OrderService) itemsToEvents(items []shareddomain.OrderItem) []events.OrderItemEvent {
	out := make([]events.OrderItemEvent, 0, len(items))
	for _, it := range items {
		out = append(out, events.OrderItemEvent{
			ProductID:   it.ProductID,
			ProductName: it.ProductName,
			SKU:         it.SKU,
			Quantity:    it.Quantity,
			UnitPrice:   it.UnitPrice,
		})
	}
	return out
}

func (s *OrderService) publish(ctx context.Context, key string, payload any) {
	if s.publisher == nil {
		return
	}
	if err := s.publisher.Publish(ctx, key, payload); err != nil {
		fmt.Printf("[order] publish %s failed: %v\n", key, err)
	}
}

func generateOrderNumber() string {
	return fmt.Sprintf("ORD-%s-%s", time.Now().Format("20060102"), uuid.New().String()[:8])
}

// generatePaymentReference crée une référence réaliste selon l'opérateur
// Format: <PREFIX><YYMMDD>.<HEURE>.<RAND5>
// Ex: MV240123.1432.A7B3F
func generatePaymentReference(method string) string {
	prefix := "MP" // Mobile Money générique
	switch method {
	case "mvola":
		prefix = "MV"
	case "orange_money", "orange":
		prefix = "OM"
	case "airtel_money", "airtel":
		prefix = "AM"
	case "store":
		prefix = "BO" // Boutique
	}
	now := time.Now()
	rand := strings.ToUpper(uuid.New().String()[:5])
	return fmt.Sprintf("%s%s.%s.%s",
		prefix,
		now.Format("060102"), // YYMMDD
		now.Format("1504"),   // HHMM
		rand,
	)
}

func (s *OrderService) CreateOrder(ctx context.Context, userID string, req shareddomain.CreateOrderRequest) (*shareddomain.Order, error) {
	defer func() { s.invalidateOrderCache(ctx, "", userID) }()
	if len(req.Items) == 0 {
		return nil, errors.New("la commande doit contenir au moins un article")
	}
	if s.catalog == nil {
		return nil, errors.New("service catalogue indisponible — impossible de valider les prix")
	}

	discounts, _ := s.catalog.ListActiveDiscounts(ctx)

	var items []shareddomain.OrderItem
	var subTotal float64
	var totalDiscount float64

	for _, itemReq := range req.Items {
		if itemReq.Quantity <= 0 {
			return nil, errors.New("quantite invalide")
		}

		product, err := s.catalog.GetProduct(ctx, itemReq.ProductID)
		if err != nil {
			return nil, fmt.Errorf("produit %s: %w", itemReq.ProductID, err)
		}
		if product.Status != "" && product.Status != shareddomain.ProductStatusActive {
			return nil, fmt.Errorf("produit indisponible: %s", product.Name)
		}
		if product.Stock < itemReq.Quantity {
			return nil, fmt.Errorf("stock insuffisant pour %s (dispo: %d)", product.Name, product.Stock)
		}

		unitPrice, lineDisc := resolvePrice(product, discounts)
		lineTotal := unitPrice * float64(itemReq.Quantity)
		totalDiscount += lineDisc * float64(itemReq.Quantity)

		name := product.Name
		sku := product.SKU
		img := ""
		if len(product.Images) > 0 {
			img = product.Images[0]
		}

		items = append(items, shareddomain.OrderItem{
			ProductID:   product.ID,
			ProductName: name,
			SKU:         sku,
			Quantity:    itemReq.Quantity,
			UnitPrice:   unitPrice,
			TotalPrice:  lineTotal,
			ImageURL:    img,
		})
		subTotal += lineTotal
	}

	shippingCost := 0.0
	if subTotal > 0 && subTotal < 500000 {
		shippingCost = 10000
	}
	tax := 0.0
	total := subTotal + shippingCost + tax

	now := time.Now().UTC()
	order := &shareddomain.Order{
		ID:              uuid.New().String(),
		OrderNumber:     generateOrderNumber(),
		UserID:          userID,
		Items:           items,
		SubTotal:        subTotal,
		ShippingCost:    shippingCost,
		Tax:             tax,
		Discount:        totalDiscount,
		Total:           total,
		Status:          shareddomain.OrderStatusPending,
		PaymentStatus:   shareddomain.PaymentStatusPending,
		PaymentMethod:   req.PaymentMethod,
		ShippingAddress: req.ShippingAddress,
		BillingAddress:  req.BillingAddress,
		Notes:           req.Notes,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if err := s.orderRepo.Create(ctx, order); err != nil {
		return nil, err
	}

	s.publish(ctx, events.RoutingOrderCreated, events.OrderCreatedEvent{
		EventID:       uuid.New().String(),
		OccurredAt:    now,
		OrderID:       order.ID,
		OrderNumber:   order.OrderNumber,
		UserID:        userID,
		Items:         s.itemsToEvents(order.Items),
		Total:         order.Total,
		Currency:      "MGA",
		PaymentMethod: order.PaymentMethod,
	})
	return order, nil
}

func resolvePrice(product *shareddomain.Product, discounts []shareddomain.Discount) (unit float64, discountPerUnit float64) {
	base := product.Price
	best := base
	for i := range discounts {
		d := &discounts[i]
		if !d.IsActive {
			continue
		}
		ok := false
		switch d.Target {
		case shareddomain.DiscountTargetGlobal:
			ok = true
		case shareddomain.DiscountTargetCategory:
			ok = d.TargetID == product.CategoryID
		case shareddomain.DiscountTargetProduct:
			ok = d.TargetID == product.ID
		}
		if !ok {
			continue
		}
		p := shareddomain.ApplyDiscount(base, d)
		if p < best {
			best = p
		}
	}
	return best, base - best
}

func (s *OrderService) GetOrder(ctx context.Context, id string) (*shareddomain.Order, error) {
	// 1. Cache
	if s.redis != nil {
		var cached shareddomain.Order
		if err := s.redis.GetJSON(ctx, cacheOrderPrefix+id, &cached); err == nil {
			return &cached, nil
		}
	}

	// 2. MongoDB
	order, err := s.orderRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}

	// 3. Cache
	if s.redis != nil && order != nil {
		_ = s.redis.SetJSON(ctx, cacheOrderPrefix+id, order, orderCacheTTL)
	}

	return order, nil
}

func (s *OrderService) GetOrderByNumber(ctx context.Context, orderNumber string) (*shareddomain.Order, error) {
	return s.orderRepo.FindByOrderNumber(ctx, orderNumber)
}

func (s *OrderService) GetUserOrders(ctx context.Context, userID string, page, limit int) ([]shareddomain.Order, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 50 {
		limit = 20
	}
	// 1. Cache (uniquement page 1)
	cacheKey := cacheUserOrdersPfx + userID + fmt.Sprintf(":p%d:l%d", page, limit)
	if s.redis != nil && page == 1 {
		var cached struct {
			Orders []shareddomain.Order `json:"orders"`
			Total  int64                `json:"total"`
		}
		if err := s.redis.GetJSON(ctx, cacheKey, &cached); err == nil {
			return cached.Orders, cached.Total, nil
		}
	}

	// 2. MongoDB (appel original)
	orders, total, err := s.orderRepo.FindByUserID(ctx, userID, page, limit)
	if err != nil {
		return nil, 0, err
	}

	// 3. Cache (uniquement page 1)
	if s.redis != nil && page == 1 {
		_ = s.redis.SetJSON(ctx, cacheKey, map[string]interface{}{
			"orders": orders,
			"total":  total,
		}, userOrdersTTL)
	}

	return orders, total, nil
}

func (s *OrderService) ListOrders(ctx context.Context, page, limit int, status string) ([]shareddomain.Order, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 50 {
		limit = 20
	}
	return s.orderRepo.List(ctx, page, limit, status)
}

func (s *OrderService) UpdateStatus(ctx context.Context, id string, status shareddomain.OrderStatus, paymentStatus shareddomain.PaymentStatus) (*shareddomain.Order, error) {
	order, err := s.orderRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	defer s.invalidateOrderCache(ctx, id, order.UserID)

	// Mise a jour du SEUL payment_status (ex: admin valide un paiement boutique)
	if status == "" {
		if paymentStatus == "" {
			return nil, errors.New("aucun changement demande")
		}
		switch paymentStatus {
		case shareddomain.PaymentStatusPending, shareddomain.PaymentStatusPaid,
			shareddomain.PaymentStatusFailed, shareddomain.PaymentStatusRefunded:
		default:
			return nil, fmt.Errorf("payment_status invalide : %s", paymentStatus)
		}
		if err := s.orderRepo.UpdateStatus(ctx, id, order.Status, paymentStatus); err != nil {
			return nil, err
		}
		order.PaymentStatus = paymentStatus
		if paymentStatus == shareddomain.PaymentStatusPaid && order.PaidAt == nil {
			now := time.Now().UTC()
			order.PaidAt = &now
		}
		order.UpdatedAt = time.Now().UTC()
		if paymentStatus == shareddomain.PaymentStatusPaid {
		s.publish(ctx, events.RoutingOrderPaid, events.OrderPaidEvent{
				EventID:       uuid.New().String(),
				OccurredAt:    time.Now().UTC(),
				OrderID:       order.ID,
				OrderNumber:   order.OrderNumber,
				UserID:        order.UserID,
				Items:         s.itemsToEvents(order.Items),
				Total:         order.Total,
				PaymentMethod: order.PaymentMethod,
			})
		}
		return order, nil
	}

	validTransitions := map[shareddomain.OrderStatus][]shareddomain.OrderStatus{
		shareddomain.OrderStatusPending:    {shareddomain.OrderStatusConfirmed, shareddomain.OrderStatusCancelled},
		shareddomain.OrderStatusConfirmed:  {shareddomain.OrderStatusProcessing, shareddomain.OrderStatusCancelled},
		shareddomain.OrderStatusProcessing: {shareddomain.OrderStatusShipped, shareddomain.OrderStatusCancelled},
		shareddomain.OrderStatusShipped:    {shareddomain.OrderStatusDelivered},
		shareddomain.OrderStatusDelivered:  {shareddomain.OrderStatusRefunded},
		shareddomain.OrderStatusCancelled:  {},
		shareddomain.OrderStatusRefunded:   {},
	}

	allowed := validTransitions[order.Status]
	ok := false
	for _, s := range allowed {
		if s == status {
			ok = true
			break
		}
	}
	if !ok && order.Status != status {
		return nil, fmt.Errorf("transition de statut invalide : %s -> %s", order.Status, status)
	}

	// ============================================================
	// VERROUILLAGE METIER
	// ============================================================
	// On ne peut pas expedier ou livrer une commande non payee
	if status == shareddomain.OrderStatusShipped || status == shareddomain.OrderStatusDelivered {
		// Verifier le payment_status actuel (ou celui qui va etre applique)
		effectivePaymentStatus := order.PaymentStatus
		if paymentStatus != "" {
			effectivePaymentStatus = paymentStatus
		}
		if effectivePaymentStatus != shareddomain.PaymentStatusPaid {
			return nil, fmt.Errorf(
				"impossible de passer la commande en '%s' sans paiement valide (paiement actuel : %s). Validez d'abord le paiement",
				status, effectivePaymentStatus,
			)
		}
	}

	if err := s.orderRepo.UpdateStatus(ctx, id, status, paymentStatus); err != nil {
		return nil, err
	}

	order.Status = status
	if paymentStatus != "" {
		order.PaymentStatus = paymentStatus
		if paymentStatus == shareddomain.PaymentStatusPaid && order.PaidAt == nil {
			now := time.Now().UTC()
			order.PaidAt = &now
		}
	}
	order.UpdatedAt = time.Now().UTC()

	if status == shareddomain.OrderStatusCancelled {
		s.publish(ctx, events.RoutingOrderCancelled, events.OrderCancelledEvent{
			EventID:     uuid.New().String(),
			OccurredAt:  time.Now().UTC(),
			OrderID:     order.ID,
			OrderNumber: order.OrderNumber,
			UserID:      order.UserID,
			Items:       s.itemsToEvents(order.Items),
			Reason:      "cancelled",
		})
	}
	if paymentStatus == shareddomain.PaymentStatusPaid || status == shareddomain.OrderStatusConfirmed {
	s.publish(ctx, events.RoutingOrderPaid, events.OrderPaidEvent{
			EventID:       uuid.New().String(),
			OccurredAt:    time.Now().UTC(),
			OrderID:       order.ID,
			OrderNumber:   order.OrderNumber,
			UserID:        order.UserID,
			Items:         s.itemsToEvents(order.Items),
			Total:         order.Total,
			PaymentMethod: order.PaymentMethod,
		})
	}
	return order, nil
}

func (s *OrderService) CancelOrder(ctx context.Context, id, userID string) (*shareddomain.Order, error) {
	defer s.invalidateOrderCache(ctx, id, userID)
	order, err := s.orderRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if order.UserID != userID {
		return nil, errors.New("acces refuse")
	}
	if order.Status != shareddomain.OrderStatusPending && order.Status != shareddomain.OrderStatusConfirmed {
		return nil, errors.New("cette commande ne peut plus etre annulee")
	}
	// Remboursement uniquement si un paiement a reellement eu lieu
	paymentStatus := shareddomain.PaymentStatus("")
	if order.PaymentStatus == shareddomain.PaymentStatusPaid {
		paymentStatus = shareddomain.PaymentStatusRefunded
	}
	return s.UpdateStatus(ctx, id, shareddomain.OrderStatusCancelled, paymentStatus)
}

// PayOrder - paiement client (mobile money / boutique)
// address : adresse de livraison renseignee au paiement (mobile money)
// pickup  : le client recupere sa commande en boutique
func (s *OrderService) PayOrder(ctx context.Context, id, userID, method, phone string, address *shareddomain.Address, pickup bool) (*shareddomain.Order, error) {
	defer s.invalidateOrderCache(ctx, id, userID)
	method = strings.ToLower(strings.TrimSpace(method))
	switch method {
	case "store", "mvola", "orange_money", "orange", "airtel_money", "airtel":
	default:
		return nil, errors.New("methode de paiement invalide")
	}
	order, err := s.orderRepo.FindByID(ctx, id)
	if err != nil {
		return nil, errors.New("commande introuvable")
	}
	if order.UserID != userID {
		return nil, errors.New("acces refuse")
	}
	if order.Status == shareddomain.OrderStatusCancelled {
		return nil, errors.New("commande annulee")
	}
	if order.PaymentStatus == shareddomain.PaymentStatusPaid {
		return order, nil // Deja payee
	}

	order.PaymentMethod = method
	if phone != "" {
		if order.Notes == "" {
			order.Notes = "Tel: " + phone
		} else {
			order.Notes = order.Notes + " | Tel: " + phone
		}
	}

	if address != nil && address.Street != "" {
		order.ShippingAddress = *address
	}
	if pickup {
		if order.Notes == "" {
			order.Notes = "Recuperation en boutique"
		} else {
			order.Notes = order.Notes + " | Recuperation en boutique"
		}
	}

	// 1. Paiement en boutique : en attente de validation par l'admin
	if method == "store" {
		order.Status = shareddomain.OrderStatusPending
		order.PaymentStatus = shareddomain.PaymentStatusPending
		if err := s.orderRepo.Update(ctx, order); err != nil {
			return nil, err
		}
		return order, nil
	}

	// 2. Paiement Mobile Money (Simulation pour la démo)
	// En production, on attendrait le webhook de l'opérateur.
	// Ici, on simule un succès immédiat.
	ref := generatePaymentReference(method)
	order.PaymentStatus = shareddomain.PaymentStatusPaid
	order.Status = shareddomain.OrderStatusConfirmed
	order.PaymentReference = ref
	
	now := time.Now().UTC()
	order.PaidAt = &now

	if err := s.orderRepo.Update(ctx, order); err != nil {
		return nil, err
	}

	// Publier l'événement pour le service de notification (email)
	s.publish(ctx, events.RoutingOrderPaid, events.OrderPaidEvent{
		EventID:       uuid.New().String(),
		OccurredAt:    now,
		OrderID:       order.ID,
		OrderNumber:   order.OrderNumber,
		UserID:        order.UserID,
		Items:         s.itemsToEvents(order.Items),
		Total:         order.Total,
		PaymentMethod: order.PaymentMethod,
	})

	return order, nil
}

func (s *OrderService) GetStats(ctx context.Context, days int) (*shareddomain.OrderStats, error) {
	if days < 1 {
		days = 30
	}
	if days > 365 {
		days = 365
	}

	// 1. Cache
	cacheKey := cacheStatsPrefix + fmt.Sprintf("%d", days)
	if s.redis != nil {
		var cached shareddomain.OrderStats
		if err := s.redis.GetJSON(ctx, cacheKey, &cached); err == nil {
			return &cached, nil
		}
	}

	// 2. MongoDB
	stats, err := s.orderRepo.GetStats(ctx, days)
	if err != nil {
		return nil, err
	}

	// 3. Cache
	if s.redis != nil && stats != nil {
		_ = s.redis.SetJSON(ctx, cacheKey, stats, statsCacheTTL)
	}

	return stats, nil
}

// ConfirmPayment — webhook operateur Mobile Money (MVola / Orange / Airtel)
// ou confirmation admin. Publie order.paid.
func (s *OrderService) ConfirmPayment(ctx context.Context, orderID, providerRef, status string) (*shareddomain.Order, error) {
	st := strings.ToLower(strings.TrimSpace(status))
	if st != "success" && st != "failed" {
		return nil, fmt.Errorf("statut de paiement invalide : %s", status)
	}
	order, err := s.orderRepo.FindByID(ctx, orderID)
	if err != nil {
		order, err = s.orderRepo.FindByOrderNumber(ctx, orderID)
		if err != nil {
			return nil, errors.New("commande introuvable")
		}
	}
	// Le webhook operateur change le statut : invalider les caches associes
	defer s.invalidateOrderCache(ctx, order.ID, order.UserID)
	if order.PaymentStatus == shareddomain.PaymentStatusPaid {
		return order, nil
	}
	if st == "failed" {
		order.PaymentStatus = shareddomain.PaymentStatusFailed
		order.UpdatedAt = time.Now().UTC()
		if err := s.orderRepo.Update(ctx, order); err != nil {
			return nil, err
		}
		return order, nil
	}
	if order.Status == shareddomain.OrderStatusCancelled {
		return nil, errors.New("commande annulee : paiement refuse")
	}
	// success
	if providerRef != "" {
		order.PaymentReference = providerRef
	}
	now := time.Now().UTC()
	order.PaidAt = &now
	order.PaymentStatus = shareddomain.PaymentStatusPaid
	if order.Status == shareddomain.OrderStatusPending {
		order.Status = shareddomain.OrderStatusConfirmed
	}
	order.UpdatedAt = now
	if err := s.orderRepo.Update(ctx, order); err != nil {
		return nil, err
	}
	s.publish(ctx, events.RoutingOrderPaid, events.OrderPaidEvent{
		EventID:       uuid.New().String(),
		OccurredAt:    now,
		OrderID:       order.ID,
		OrderNumber:   order.OrderNumber,
		UserID:        order.UserID,
		Items:         s.itemsToEvents(order.Items),
		Total:         order.Total,
		PaymentMethod: order.PaymentMethod,
	})
	return order, nil
}

// GenerateInvoice attribue un numero de facture si paiement confirme
func (s *OrderService) GenerateInvoice(ctx context.Context, orderID string) (*shareddomain.Order, error) {
	order, err := s.orderRepo.FindByID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.InvoiceNumber != "" {
		return order, nil
	}
	// REGLE METIER : la facture n'est disponible qu'APRES paiement effectue,
	// quel que soit le mode (mobile money ou boutique).
	if order.PaymentStatus != shareddomain.PaymentStatusPaid {
		return nil, errors.New("facture disponible uniquement apres paiement effectue")
	}
	order.InvoiceNumber = fmt.Sprintf("FAC-%s-%s", time.Now().Format("20060102"), order.OrderNumber[len(order.OrderNumber)-8:])
	order.UpdatedAt = time.Now().UTC()
	if err := s.orderRepo.Update(ctx, order); err != nil {
		return nil, err
	}
	return order, nil
}

// GetInvoice payload structure pour impression admin
func (s *OrderService) GetInvoice(ctx context.Context, orderID string) (map[string]interface{}, error) {
	order, err := s.GenerateInvoice(ctx, orderID)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"invoice_number":    order.InvoiceNumber,
		"order_number":      order.OrderNumber,
		"order_id":          order.ID,
		"user_id":           order.UserID,
		"items":             order.Items,
		"sub_total":         order.SubTotal,
		"shipping_cost":     order.ShippingCost,
		"discount":          order.Discount,
		"tax":               order.Tax,
		"total":             order.Total,
		"currency":          "MGA",
		"payment_method":    order.PaymentMethod,
		"payment_status":    order.PaymentStatus,
		"payment_reference": order.PaymentReference,
		"paid_at":           order.PaidAt,
		"shipping_address":  order.ShippingAddress,
		"issued_at":         time.Now().UTC(),
		"created_at":        order.CreatedAt,
	}, nil
}

func (s *OrderService) BuildInvoicePDF(ctx context.Context, orderID string) ([]byte, string, error) {
	order, err := s.GenerateInvoice(ctx, orderID)
	if err != nil {
		return nil, "", err
	}
	
	// On prépare les lignes pour le PDF
	lines := make([]pdf.InvoiceLine, 0, len(order.Items))
	for _, it := range order.Items {
		lines = append(lines, pdf.InvoiceLine{
			Name:      it.ProductName,
			Quantity:  it.Quantity,
			UnitPrice: it.UnitPrice,
			Total:     it.TotalPrice,
		})
	}
	
	// On prépare l'adresse
	addressStr := ""
	isPickup := strings.Contains(strings.ToLower(order.Notes), "retrait en boutique")
	if order.ShippingAddress.Street != "" {
		addressStr = fmt.Sprintf("%s, %s", order.ShippingAddress.Street, order.ShippingAddress.City)
	}

	data := pdf.InvoiceData{
		Title:         "FACTURE L'AMI",
		ShopName:      "L'AMI - Assistance & Maintenance",
		ShopAddress:   "Toamasina, Madagascar",
		InvoiceNumber: order.InvoiceNumber,
		OrderNumber:   order.OrderNumber,
		Date:          order.CreatedAt.Format("02/01/2006"),
		ClientName:    order.ShippingAddress.Street, // Si tu as un champ Nom dans l'order, mets-le ici
		PaymentMethod: order.PaymentMethod,
		IsPickup:      isPickup,
		Address:       addressStr,
		Lines:         lines,
		Total:         order.Total,
	}
	
	pdfBytes := pdf.GenerateInvoice(data)
	return pdfBytes, order.InvoiceNumber + ".pdf", nil
}


// ============================================================
// CACHE REDIS
// ============================================================
const (
	cacheOrderPrefix    = "cache:order:"
	cacheUserOrdersPfx  = "cache:orders:user:"
	cacheStatsPrefix    = "cache:orders:stats:"

	orderCacheTTL  = 5 * time.Minute
	userOrdersTTL  = 2 * time.Minute
	statsCacheTTL  = 30 * time.Minute
)

// invalidateOrderCache supprime les caches lies a une commande.
func (s *OrderService) invalidateOrderCache(ctx context.Context, orderID, userID string) {
	if s.redis == nil {
		return
	}
	keys := []string{cacheOrderPrefix + orderID}
	if userID != "" {
		// Les cles reelles portent un suffixe ":p<page>:l<limit>" -> pattern wildcard
		raw := s.redis.Raw()
		var userKeys []string
		var cursor uint64
		for {
			k, c, _ := raw.Scan(ctx, cursor, cacheUserOrdersPfx+userID+":*", 100).Result()
			userKeys = append(userKeys, k...)
			cursor = c
			if cursor == 0 { break }
		}
		keys = append(keys, userKeys...)
	}
	_ = s.redis.Del(ctx, keys...)

	// Invalider aussi les stats
	raw := s.redis.Raw()
	var keys2 []string
		var cursor2 uint64
		for {
			k, c, _ := raw.Scan(ctx, cursor2, cacheStatsPrefix+"*", 100).Result()
			keys2 = append(keys2, k...)
			cursor2 = c
			if cursor2 == 0 { break }
		}
	if len(keys2) > 0 {
		_ = s.redis.Del(ctx, keys2...)
	}
}
