package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	redisclient "github.com/lami-platform/shared/pkg/redis"
	"regexp"
	"strings"
	"github.com/google/uuid"

	shareddomain "github.com/lami-platform/shared/domain"
	"github.com/lami-platform/shared/pkg/logger"
	"github.com/lami-platform/services/catalog/internal/domain"
)

type CatalogService struct {
	productRepo  domain.ProductRepository
	categoryRepo domain.CategoryRepository
	discountRepo domain.DiscountRepository
	redis        *redisclient.Client
}

func NewCatalogService(
	productRepo domain.ProductRepository,
	categoryRepo domain.CategoryRepository,
	discountRepo domain.DiscountRepository,
	redis *redisclient.Client,
) *CatalogService {
	return &CatalogService{
		productRepo:  productRepo,
		categoryRepo: categoryRepo,
		discountRepo: discountRepo,
		redis:        redis,
	}
}

// ============================================================
// CACHE REDIS
// ============================================================
const (
	cacheProductPrefix   = "cache:product:"
	cachePopularKey      = "cache:products:popular:"
	cacheCategoriesKey   = "cache:categories"
	cacheListPrefix      = "cache:products:list:"

	productCacheTTL   = 10 * time.Minute
	popularCacheTTL   = 5 * time.Minute
	categoriesCacheTTL = 1 * time.Hour
	listCacheTTL      = 2 * time.Minute
)

// hashFilter cree une cle unique pour un filtre.
func hashFilter(v interface{}) string {
	data, _ := json.Marshal(v)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:8])
}

// invalidateProductCache supprime tout le cache produit.
func (s *CatalogService) invalidateProductCache(ctx context.Context, productID string) {
	if s.redis == nil {
		return
	}
	keys := []string{
		cacheProductPrefix + productID,
		cacheCategoriesKey,
	}
	_ = s.redis.Del(ctx, keys...)

	// Supprimer aussi toutes les listes en cache
	raw := s.redis.Raw()
	patterns := []string{
		cachePopularKey + "*",
		cacheListPrefix + "*",
	}
	for _, pattern := range patterns {
		var keys []string
		var cursor uint64
		var err error
		for {
			var k []string
			var c uint64
			k, c, err = raw.Scan(ctx, cursor, pattern, 100).Result()
			if err != nil { break }
			keys = append(keys, k...)
			cursor = c
			if cursor == 0 { break }
		}
		if err == nil && len(keys) > 0 {
			_ = s.redis.Del(ctx, keys...)
		}
	}
}

func slugify(s string) string {
	s = strings.ToLower(s)
	reg := regexp.MustCompile(`[^a-z0-9]+`)
	s = reg.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	return s
}

func (s *CatalogService) CreateProduct(ctx context.Context, req shareddomain.CreateProductRequest) (*shareddomain.Product, error) {
	defer func() {
		if s.redis != nil {
			raw := s.redis.Raw()
			keys, _ := raw.Keys(ctx, cachePopularKey+"*").Result()
			keys2, _ := raw.Keys(ctx, cacheListPrefix+"*").Result()
			allKeys := append(keys, keys2...)
			if len(allKeys) > 0 {
				_ = s.redis.Del(ctx, allKeys...)
			}
		}
	}()

	now := time.Now().UTC()
	product := &shareddomain.Product{
		ID:               uuid.New().String(),
		Name:             req.Name,
		Slug:             slugify(req.Name) + "-" + uuid.New().String()[:8],
		Description:      req.Description,
		ShortDescription: req.ShortDescription,
		SKU:              req.SKU,
		CategoryID:       req.CategoryID,
		Brand:            req.Brand,
		Price:            req.Price,
		CompareAtPrice:   req.CompareAtPrice,
		Stock:            req.Stock,
		StockAlert:       req.StockAlert,
		Images:           req.Images,
		Attributes:       req.Attributes,
		Tags:             req.Tags,
		UsageTags:        req.UsageTags,
		Compatibilities:  req.Compatibilities,
		Status:           shareddomain.ProductStatusActive,
		IsFeatured:       req.IsFeatured,
		Rating:           0,
		ReviewCount:      0,
		SalesCount:       0,
		ViewCount:        0,
		PopularityScore:  0,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	if product.Images == nil {
		product.Images = []string{}
	}
	if product.Attributes == nil {
		product.Attributes = map[string]interface{}{}
	}

	if err := s.productRepo.Create(ctx, product); err != nil {
		return nil, err
	}
	return product, nil
}

func (s *CatalogService) GetProduct(ctx context.Context, id string) (*shareddomain.Product, error) {
	// 1. Essayer le cache
	if s.redis != nil {
		var cached shareddomain.Product
		if err := s.redis.GetJSON(ctx, cacheProductPrefix+id, &cached); err == nil {
			return &cached, nil
		}
	}

	// 2. MongoDB
	product, err := s.productRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}

	// 3. Mettre en cache (avant le tracking vues)
	if s.redis != nil && product != nil {
		_ = s.redis.SetJSON(ctx, cacheProductPrefix+id, product, productCacheTTL)
	}
	// Tracking vues (fire-and-forget pour la perf)
	_ = s.productRepo.IncrementViews(ctx, id)
	product.ViewCount++
	product.PopularityScore = ComputePopularityScore(product)
	return product, nil
}

func (s *CatalogService) GetProductBySlug(ctx context.Context, slug string) (*shareddomain.Product, error) {
	return s.productRepo.FindBySlug(ctx, slug)
}

func (s *CatalogService) ListProducts(ctx context.Context, filter shareddomain.ProductFilter) ([]shareddomain.Product, int64, error) {
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.Limit < 1 {
		filter.Limit = 20
	}
	if filter.Limit > 1000 {
		filter.Limit = 1000
	}
	if filter.SortBy == "popularity" || filter.SortBy == "popularity_score" {
		return s.listPopularPaged(ctx, filter)
	}
	return s.productRepo.List(ctx, filter)
}

// ComputePopularityScore - algorithme de popularité L'AMI
// score = ventes*50 + vues*2 + (note * avis)*8 + featured*100 + boost récence
func ComputePopularityScore(p *shareddomain.Product) float64 {
	if p == nil {
		return 0
	}
	score := float64(p.SalesCount)*50.0 + float64(p.ViewCount)*2.0
	score += p.Rating * float64(p.ReviewCount) * 8.0
	if p.IsFeatured {
		score += 100
	}
	// Boost récence : max +50 si créé il y a moins de 30 jours
	days := time.Since(p.CreatedAt).Hours() / 24
	if days < 0 {
		days = 0
	}
	if days <= 30 {
		score += 50 * (1 - days/30)
	}
	// Pénalité rupture de stock légère
	if p.Stock <= 0 {
		score *= 0.4
	}
	return score
}

func (s *CatalogService) ListPopular(ctx context.Context, limit int) ([]shareddomain.Product, error) {
	if limit < 1 {
		limit = 8
	}

	// 1. Essayer le cache
	cacheKey := cachePopularKey + fmt.Sprintf("%d", limit)
	if s.redis != nil {
		var cached []shareddomain.Product
		if err := s.redis.GetJSON(ctx, cacheKey, &cached); err == nil {
			return cached, nil
		}
	}

	// 2. MongoDB
	products, _, err := s.listPopularPaged(ctx, shareddomain.ProductFilter{Limit: limit})
	if err != nil {
		return nil, err
	}

	// 3. Cache
	if s.redis != nil {
		_ = s.redis.SetJSON(ctx, cacheKey, products, popularCacheTTL)
	}

	return products, nil
}


func (s *CatalogService) listPopularPaged(ctx context.Context, filter shareddomain.ProductFilter) ([]shareddomain.Product, int64, error) {
	products, err := s.productRepo.ListByPopularity(ctx, filter.Limit)
	if err != nil {
		return nil, 0, err
	}
	return products, int64(len(products)), nil
}

func (s *CatalogService) RecordSale(ctx context.Context, productID string, qty int) error {
	return s.productRepo.IncrementSales(ctx, productID, qty)
}

func (s *CatalogService) DecrementStock(ctx context.Context, productID string, qty int) error {
	return s.productRepo.DecrementStock(ctx, productID, qty)
}

func (s *CatalogService) Restock(ctx context.Context, productID string, qty int) error {
	return s.productRepo.IncrementStock(ctx, productID, qty)
}

// ApplyOrderCreated : reserve stock a la creation de commande
func (s *CatalogService) ApplyOrderCreated(ctx context.Context, items []struct {
	ProductID string
	Quantity  int
}) error {
	for _, it := range items {
		if err := s.DecrementStock(ctx, it.ProductID, it.Quantity); err != nil {
			return err
		}
	}
	return nil
}

// ApplyOrderPaid : enregistre les ventes (popularite)
func (s *CatalogService) ApplyOrderPaid(ctx context.Context, items []struct {
	ProductID string
	Quantity  int
}) error {
	for _, it := range items {
		_ = s.RecordSale(ctx, it.ProductID, it.Quantity)
	}
	return nil
}

// ApplyOrderCancelled : restock
func (s *CatalogService) ApplyOrderCancelled(ctx context.Context, items []struct {
	ProductID string
	Quantity  int
}) error {
	for _, it := range items {
		_ = s.Restock(ctx, it.ProductID, it.Quantity)
	}
	return nil
}

func (s *CatalogService) UpdateProduct(ctx context.Context, id string, req shareddomain.CreateProductRequest) (*shareddomain.Product, error) {
	defer s.invalidateProductCache(ctx, id)

	product, err := s.productRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}

	product.Name = req.Name
	product.Description = req.Description
	product.ShortDescription = req.ShortDescription
	product.SKU = req.SKU
	product.CategoryID = req.CategoryID
	product.Brand = req.Brand
	product.Price = req.Price
	product.CompareAtPrice = req.CompareAtPrice
	product.Stock = req.Stock
	product.StockAlert = req.StockAlert
	product.Images = req.Images
	product.Attributes = req.Attributes
	product.Tags = req.Tags
	product.UsageTags = req.UsageTags
	product.Compatibilities = req.Compatibilities
	product.IsFeatured = req.IsFeatured
	product.UpdatedAt = time.Now().UTC()

	if err := s.productRepo.Update(ctx, product); err != nil {
		return nil, err
	}
	return product, nil
}

func (s *CatalogService) DeleteProduct(ctx context.Context, id string) error {
	defer s.invalidateProductCache(ctx, id)

	return s.productRepo.Delete(ctx, id)
}

func (s *CatalogService) CreateCategory(ctx context.Context, name, description string, parentID *string) (*shareddomain.Category, error) {
	now := time.Now().UTC()
	cat := &shareddomain.Category{
		ID:          uuid.New().String(),
		Name:        name,
		Slug:        slugify(name),
		Description: description,
		ParentID:    parentID,
		Order:       0,
		IsActive:    true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.categoryRepo.Create(ctx, cat); err != nil {
		return nil, err
	}
	return cat, nil
}

func (s *CatalogService) ListCategories(ctx context.Context) ([]shareddomain.Category, error) {
	// 1. Essayer le cache
	if s.redis != nil {
		var cached []shareddomain.Category
		if err := s.redis.GetJSON(ctx, cacheCategoriesKey, &cached); err == nil {
			return cached, nil
		}
	}

	// 2. MongoDB
	categories, err := s.categoryRepo.ListTree(ctx)
	if err != nil {
		return nil, err
	}

	// 3. Mettre en cache
	if s.redis != nil {
		_ = s.redis.SetJSON(ctx, cacheCategoriesKey, categories, categoriesCacheTTL)
	}

	return categories, nil
}

func (s *CatalogService) GetCategory(ctx context.Context, id string) (*shareddomain.Category, error) {
	return s.categoryRepo.FindByID(ctx, id)
}

func (s *CatalogService) SeedCategories(ctx context.Context) error {
	categories := []struct {
		Name        string
		Description string
	}{
		{"CPU", "Processeurs"},
		{"GPU", "Cartes graphiques"},
		{"RAM", "Memoires vives"},
		{"Stockage", "SSD et HDD"},
		{"Carte mere", "Cartes meres"},
		{"Alimentation", "Blocs d'alimentation"},
		{"Boitier", "Boitiers PC"},
		{"Refroidissement", "Ventilateurs et watercooling"},
		{"Peripheriques", "Claviers, souris, ecrans"},
		{"PC Complets", "Configurations pre-assemblees"},
	}

	for _, c := range categories {
		existing, _ := s.categoryRepo.FindBySlug(ctx, slugify(c.Name))
		if existing != nil {
			continue
		}
		_, err := s.CreateCategory(ctx, c.Name, c.Description, nil)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *CatalogService) SeedSampleProducts(ctx context.Context) error {
	cats, err := s.categoryRepo.List(ctx)
	if err != nil || len(cats) == 0 {
		return errors.New("categories non disponibles")
	}

	catMap := make(map[string]string)
	for _, c := range cats {
		catMap[c.Name] = c.ID
	}

	samples := []shareddomain.CreateProductRequest{
		{
			Name: "AMD Ryzen 7 7800X3D", Description: "Processeur gaming haut de gamme avec cache 3D V-Cache",
			SKU: "CPU-AMD-7800X3D", CategoryID: catMap["CPU"], Brand: "AMD", Price: 449.99, Stock: 25, StockAlert: 5,
			UsageTags: []string{"gaming", "streaming"}, Attributes: map[string]interface{}{"cores": 8, "threads": 16, "socket": "AM5"},
			IsFeatured: true,
		},
		{
			Name: "NVIDIA GeForce RTX 4070 Ti", Description: "Carte graphique performante pour le gaming 1440p/4K",
			SKU: "GPU-NV-4070TI", CategoryID: catMap["GPU"], Brand: "NVIDIA", Price: 799.99, Stock: 12, StockAlert: 3,
			UsageTags: []string{"gaming", "creation"}, Attributes: map[string]interface{}{"vram": "12GB", "memory_type": "GDDR6X"},
			IsFeatured: true,
		},
		{
			Name: "Corsair Vengeance 32GB DDR5-6000", Description: "Kit memoire DDR5 haute performance",
			SKU: "RAM-COR-32GB-6000", CategoryID: catMap["RAM"], Brand: "Corsair", Price: 129.99, Stock: 40, StockAlert: 10,
			UsageTags: []string{"gaming", "bureautique"}, Attributes: map[string]interface{}{"capacity": "32GB", "speed": "6000MHz"},
		},
		{
			Name: "Samsung 990 PRO 2TB", Description: "SSD NVMe ultra-rapide",
			SKU: "SSD-SAM-990PRO-2T", CategoryID: catMap["Stockage"], Brand: "Samsung", Price: 189.99, Stock: 30, StockAlert: 8,
			UsageTags: []string{"gaming", "creation"}, Attributes: map[string]interface{}{"capacity": "2TB", "interface": "PCIe 4.0"},
		},
		{
			Name: "PC Gaming L'AMI Ultimate", Description: "Configuration complete optimisee pour le gaming 4K",
			SKU: "PC-LAMI-ULTIMATE", CategoryID: catMap["PC Complets"], Brand: "L'AMI", Price: 2499.99, Stock: 5, StockAlert: 2,
			UsageTags: []string{"gaming"}, IsFeatured: true,
			Attributes: map[string]interface{}{"cpu": "Ryzen 7 7800X3D", "gpu": "RTX 4070 Ti", "ram": "32GB", "storage": "2TB SSD"},
		},
	}

	// Stats de popularité initiales (demo réaliste)
	seedStats := map[string]struct {
		Sales, Views, Reviews int
		Rating                float64
	}{
		"CPU-AMD-7800X3D":   {Sales: 48, Views: 920, Reviews: 34, Rating: 4.8},
		"GPU-NV-4070TI":     {Sales: 36, Views: 1100, Reviews: 28, Rating: 4.7},
		"RAM-COR-32GB-6000": {Sales: 62, Views: 540, Reviews: 19, Rating: 4.5},
		"SSD-SAM-990PRO-2T": {Sales: 55, Views: 610, Reviews: 22, Rating: 4.9},
		"PC-LAMI-ULTIMATE":  {Sales: 14, Views: 780, Reviews: 11, Rating: 4.6},
	}

	for _, p := range samples {
		// ✅ Idempotence par SKU (identifiant métier unique)
		existing, err := s.productRepo.FindBySKU(ctx, p.SKU)
		if err != nil {
			return err
		}
		if existing != nil {
			logger.Info().Str("sku", p.SKU).Msg("Seed: produit deja present, ignore")
			continue
		}

		product, err := s.CreateProduct(ctx, p)
		if err != nil {
			return err
		}
		if st, ok := seedStats[p.SKU]; ok {
			product.SalesCount = st.Sales
			product.ViewCount = st.Views
			product.ReviewCount = st.Reviews
			product.Rating = st.Rating
			product.PopularityScore = ComputePopularityScore(product)
			_ = s.productRepo.Update(ctx, product)
		}
	}
	return nil
}

// --- Promotions ---

func (s *CatalogService) CreateDiscount(ctx context.Context, req shareddomain.CreateDiscountRequest) (*shareddomain.Discount, error) {
	if s.discountRepo == nil {
		return nil, errors.New("service promotions indisponible")
	}
	dtype := shareddomain.DiscountType(req.Type)
	if dtype != shareddomain.DiscountTypePercentage && dtype != shareddomain.DiscountTypeFixedAmount {
		return nil, errors.New("type invalide: percentage ou fixed_amount")
	}
	target := shareddomain.DiscountTarget(req.Target)
	if target != shareddomain.DiscountTargetGlobal &&
		target != shareddomain.DiscountTargetCategory &&
		target != shareddomain.DiscountTargetProduct {
		return nil, errors.New("cible invalide: global, category ou product")
	}
	if target != shareddomain.DiscountTargetGlobal && req.TargetID == "" {
		return nil, errors.New("target_id requis pour categorie ou produit")
	}
	if dtype == shareddomain.DiscountTypePercentage && req.Value > 100 {
		return nil, errors.New("pourcentage max 100%")
	}
	active := true
	if req.IsActive != nil {
		active = *req.IsActive
	}
	now := time.Now().UTC()
	d := &shareddomain.Discount{
		ID:          uuid.New().String(),
		Name:        req.Name,
		Type:        dtype,
		Value:       req.Value,
		Target:      target,
		TargetID:    req.TargetID,
		TargetLabel: req.TargetLabel,
		IsActive:    active,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.discountRepo.Create(ctx, d); err != nil {
		return nil, err
	}
	return d, nil
}

func (s *CatalogService) ListDiscounts(ctx context.Context) ([]shareddomain.Discount, error) {
	if s.discountRepo == nil {
		return []shareddomain.Discount{}, nil
	}
	return s.discountRepo.List(ctx)
}

func (s *CatalogService) ListActiveDiscounts(ctx context.Context) ([]shareddomain.Discount, error) {
	if s.discountRepo == nil {
		return []shareddomain.Discount{}, nil
	}
	return s.discountRepo.ListActive(ctx)
}

func (s *CatalogService) ToggleDiscount(ctx context.Context, id string) (*shareddomain.Discount, error) {
	d, err := s.discountRepo.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	d.IsActive = !d.IsActive
	d.UpdatedAt = time.Now().UTC()
	if err := s.discountRepo.Update(ctx, d); err != nil {
		return nil, err
	}
	return d, nil
}

func (s *CatalogService) DeleteDiscount(ctx context.Context, id string) error {
	return s.discountRepo.Delete(ctx, id)
}

// BestDiscountForProduct choisit la meilleure promo applicable (prix final le plus bas)
func (s *CatalogService) BestDiscountForProduct(ctx context.Context, product *shareddomain.Product) *shareddomain.Discount {
	if product == nil || s.discountRepo == nil {
		return nil
	}
	list, err := s.discountRepo.ListActive(ctx)
	if err != nil || len(list) == 0 {
		return nil
	}
	var best *shareddomain.Discount
	bestPrice := product.Price
	for i := range list {
		d := &list[i]
		applicable := false
		switch d.Target {
		case shareddomain.DiscountTargetGlobal:
			applicable = true
		case shareddomain.DiscountTargetCategory:
			applicable = d.TargetID == product.CategoryID
		case shareddomain.DiscountTargetProduct:
			applicable = d.TargetID == product.ID
		}
		if !applicable {
			continue
		}
		p := shareddomain.ApplyDiscount(product.Price, d)
		if p < bestPrice {
			bestPrice = p
			best = d
		}
	}
	return best
}

// BulkCreateResult resume d'import
type BulkCreateResult struct {
	Created int      `json:"created"`
	Failed  int      `json:"failed"`
	Errors  []string `json:"errors,omitempty"`
	IDs     []string `json:"ids,omitempty"`
}

func (s *CatalogService) BulkCreateProducts(ctx context.Context, reqs []shareddomain.CreateProductRequest) (*BulkCreateResult, error) {
	result := &BulkCreateResult{}
	if len(reqs) == 0 {
		return result, errors.New("aucun produit a importer")
	}
	if len(reqs) > 5000 {
		return nil, errors.New("maximum 5000 produits par import")
	}

	// Cache des SKUs existants (pour éviter les doublons)
	existing, _ := s.productRepo.FindBySKUs(ctx, func() []string {
		skus := make([]string, 0, len(reqs))
		for _, r := range reqs {
			if r.SKU != "" {
				skus = append(skus, r.SKU)
			}
		}
		return skus
	}())
	existingSet := make(map[string]bool, len(existing))
	for _, p := range existing {
		existingSet[p.SKU] = true
	}

	for i, req := range reqs {
		if req.Name == "" || req.SKU == "" || req.CategoryID == "" || req.Price <= 0 {
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("ligne %d: nom, SKU, categorie et prix obligatoires", i+1))
			continue
		}
		if req.Brand == "" {
			req.Brand = "Generic"
		}
		// Ignore les SKUs déjà existants
		if existingSet[req.SKU] {
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("ligne %d (%s): SKU deja existant (ignore)", i+1, req.SKU))
			continue
		}
		p, err := s.CreateProduct(ctx, req)
		if err != nil {
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("ligne %d (%s): %s", i+1, req.SKU, err.Error()))
			continue
		}
		existingSet[p.SKU] = true
		result.Created++
		result.IDs = append(result.IDs, p.ID)
	}
	return result, nil
}
// FindCategoryIDByName cherche une categorie par nom (insensible a la casse)
func (s *CatalogService) FindCategoryIDByName(ctx context.Context, name string) (string, error) {
	cats, err := s.categoryRepo.List(ctx)
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, c := range cats {
		if strings.ToLower(c.Name) == lower {
			return c.ID, nil
		}
	}
	return "", errors.New("categorie introuvable: " + name)
}

// ============================================================
// AJOUT : Gestion avancee des categories (Update, Delete, Merge)
// ============================================================

// UpdateCategory met a jour le nom et la description d'une categorie.
func (s *CatalogService) UpdateCategory(
	ctx context.Context,
	id string,
	name string,
	description string,
) (*shareddomain.Category, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("le nom de la categorie est obligatoire")
	}

	existing, err := s.categoryRepo.FindByID(ctx, id)
	if err != nil || existing == nil {
		return nil, errors.New("categorie introuvable")
	}

	existing.Name = strings.TrimSpace(name)
	existing.Description = description
	existing.Slug = slugify(existing.Name)
	existing.UpdatedAt = time.Now().UTC()

	if err := s.categoryRepo.Update(ctx, existing); err != nil {
		return nil, fmt.Errorf("mise a jour impossible: %w", err)
	}

	logger.Info().Str("category_id", id).Str("name", existing.Name).Msg("Categorie mise a jour")
	return existing, nil
}

// DeleteCategory supprime une categorie.
// Si la categorie contient des produits, `reassignTo` est obligatoire.
// Retourne le nombre de produits reaffectes.
func (s *CatalogService) DeleteCategory(
	ctx context.Context,
	id string,
	reassignTo string,
) (int64, error) {
	existing, err := s.categoryRepo.FindByID(ctx, id)
	if err != nil || existing == nil {
		return 0, errors.New("categorie introuvable")
	}

	// Compter les produits
	count, err := s.categoryRepo.CountProducts(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("impossible de compter les produits: %w", err)
	}

	// Si des produits existent, reaffectation obligatoire
	if count > 0 {
		if reassignTo == "" {
			return 0, fmt.Errorf(
				"cette categorie contient %d produit(s). "+
					"Indiquez une categorie de reaffectation.", count)
		}

		if reassignTo == id {
			return 0, errors.New("impossible de reaffecter vers la meme categorie")
		}

		target, err := s.categoryRepo.FindByID(ctx, reassignTo)
		if err != nil || target == nil {
			return 0, errors.New("categorie cible introuvable")
		}

		moved, err := s.categoryRepo.ReassignProducts(ctx, id, reassignTo)
		if err != nil {
			return 0, fmt.Errorf("reaffectation echouee: %w", err)
		}

		logger.Info().
			Str("from", id).
			Str("to", reassignTo).
			Int64("moved", moved).
			Msg("Produits reaffectes")
	}

	if err := s.categoryRepo.Delete(ctx, id); err != nil {
		return 0, fmt.Errorf("suppression echouee: %w", err)
	}

	logger.Info().Str("category_id", id).Msg("Categorie supprimee")
	return count, nil
}

// MergeCategories deplace tous les produits de `fromID` vers `toID`,
// puis supprime `fromID`. Retourne le nombre de produits deplaces.
func (s *CatalogService) MergeCategories(
	ctx context.Context,
	fromID string,
	toID string,
) (int64, error) {
	if fromID == toID {
		return 0, errors.New("les categories source et cible doivent etre differentes")
	}

	source, err := s.categoryRepo.FindByID(ctx, fromID)
	if err != nil || source == nil {
		return 0, errors.New("categorie source introuvable")
	}

	target, err := s.categoryRepo.FindByID(ctx, toID)
	if err != nil || target == nil {
		return 0, errors.New("categorie cible introuvable")
	}

	moved, err := s.categoryRepo.ReassignProducts(ctx, fromID, toID)
	if err != nil {
		return 0, fmt.Errorf("fusion echouee: %w", err)
	}

	if err := s.categoryRepo.Delete(ctx, fromID); err != nil {
		return 0, fmt.Errorf("suppression source echouee: %w", err)
	}

	logger.Info().
		Str("from", fromID).
		Str("from_name", source.Name).
		Str("to", toID).
		Str("to_name", target.Name).
		Int64("moved", moved).
		Msg("Categories fusionnees")

	return moved, nil
}


// ============================================================
// AJOUT : Recommandations de produits similaires
// ============================================================

func (s *CatalogService) FindSimilarProducts(
	ctx context.Context,
	productID string,
	limit int,
) ([]shareddomain.Product, error) {
	if limit <= 0 {
		limit = 4
	}
	if limit > 12 {
		limit = 12
	}
	return s.productRepo.FindSimilar(ctx, productID, limit)
}