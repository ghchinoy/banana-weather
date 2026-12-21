// Package database provides Firestore persistence for weather locations and presets.
package database

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrNotFound is returned when a requested location document does not exist.
var ErrNotFound = errors.New("location not found")

// ErrPresetProtected is returned when a public cache write attempts to overwrite an admin-curated preset.
var ErrPresetProtected = errors.New("cannot overwrite admin-curated preset")

// IsNotFound reports whether err represents a missing location document.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrNotFound) || status.Code(err) == codes.NotFound
}

// Client wraps a Google Cloud Firestore client for the Banana Weather database.
type Client struct {
	fs *firestore.Client
}

// NewClient initializes a Firestore client connected to the specified project and database ID.
func NewClient(ctx context.Context, projectID, databaseID string) (*Client, error) {
	log.Printf("Initializing Firestore. Project: %s, Database: %s", projectID, databaseID)

	// Create client with specific database ID
	client, err := firestore.NewClientWithDatabase(ctx, projectID, databaseID)
	if err != nil {
		return nil, fmt.Errorf("failed to create firestore client: %w", err)
	}

	return &Client{fs: client}, nil
}

// Close closes the Firestore client.
func (c *Client) Close() error {
	return c.fs.Close()
}

// Location represents a weather location document stored in the Firestore "locations" collection.
type Location struct {
	ID          string    `firestore:"id" json:"id"`
	Name        string    `firestore:"name" json:"name"`             // Display Name
	Category    string    `firestore:"category" json:"category"`     // Grouping
	CityQuery   string    `firestore:"city_query" json:"city_query"` // Original input
	ImageURL    string    `firestore:"image_url" json:"image_url"`
	VideoURL    string    `firestore:"video_url" json:"video_url"`
	AltText     string    `firestore:"alt_text,omitempty" json:"alt_text,omitempty"`
	IsPreset    bool      `firestore:"is_preset" json:"is_preset"` // Admin managed?
	LastUpdated time.Time `firestore:"last_updated" json:"last_updated"`
}

// -- Methods --

// GetPresets returns all locations where is_preset = true.
func (c *Client) GetPresets(ctx context.Context) ([]Location, error) {
	var presets []Location
	iter := c.fs.Collection("locations").Where("is_preset", "==", true).Documents(ctx)
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var loc Location
		if err := doc.DataTo(&loc); err != nil {
			log.Printf("Failed to parse preset doc %s: %v", doc.Ref.ID, err)
			continue
		}
		presets = append(presets, loc)
	}
	return presets, nil
}

// UpsertLocation creates or updates a location document.
func (c *Client) UpsertLocation(ctx context.Context, loc Location) error {
	// Use ID as document ID if possible, ensuring uniqueness.
	// If ID is empty (new user search), maybe hash the city query?
	// For presets, ID is set.

	if loc.ID == "" {
		return fmt.Errorf("location ID is required")
	}

	loc.LastUpdated = time.Now()
	_, err := c.fs.Collection("locations").Doc(loc.ID).Set(ctx, loc)
	return err
}

// UpsertCachedLocation creates or updates a non-preset cached location document.
// It runs inside a Firestore transaction to ensure an existing admin-curated preset
// (is_preset == true) is never overwritten or demoted by public weather requests.
func (c *Client) UpsertCachedLocation(ctx context.Context, loc Location) error {
	if loc.ID == "" {
		return fmt.Errorf("location ID is required")
	}

	loc.IsPreset = false
	loc.LastUpdated = time.Now()

	docRef := c.fs.Collection("locations").Doc(loc.ID)
	return c.fs.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		doc, err := tx.Get(docRef)
		if err != nil {
			if status.Code(err) != codes.NotFound {
				return err
			}
		} else {
			var existing Location
			if err := doc.DataTo(&existing); err != nil {
				return err
			}
			if existing.IsPreset {
				return fmt.Errorf("%w: %s", ErrPresetProtected, loc.ID)
			}
		}
		return tx.Set(docRef, loc)
	})
}

// GetLocation retrieves a location by ID.
func (c *Client) GetLocation(ctx context.Context, id string) (*Location, error) {
	doc, err := c.fs.Collection("locations").Doc(id).Get(ctx)
	if err != nil {
		return nil, err // Returns NotFound status code if missing
	}
	var loc Location
	if err := doc.DataTo(&loc); err != nil {
		return nil, err
	}
	return &loc, nil
}

// Stats holds aggregate counts and activity timestamps for the locations collection.
type Stats struct {
	TotalLocations int64     `json:"total_locations"`
	Presets        int64     `json:"presets"`
	UserGenerated  int64     `json:"user_generated"`
	LastUpdated    time.Time `json:"last_updated"`
}

// GetStats returns aggregate statistics about the locations collection.
func (c *Client) GetStats(ctx context.Context) (*Stats, error) {
	coll := c.fs.Collection("locations")

	// 1. Total Count
	// NewAggregationQuery needs addressable Query
	qTotal := coll.Query
	aggTotal := qTotal.NewAggregationQuery().WithCount("total")
	resTotal, err := aggTotal.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to count total: %w", err)
	}
	var total int64
	if val, ok := resTotal["total"]; ok {
		if v, ok := val.(*firestorepb.Value); ok {
			total = v.GetIntegerValue()
		} else if v, ok := val.(int64); ok {
			total = v
		}
	}

	// 2. Preset Count
	qPresets := coll.Where("is_preset", "==", true)
	aggPresets := qPresets.NewAggregationQuery().WithCount("count")
	resPresets, err := aggPresets.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to count presets: %w", err)
	}

	var presets int64
	if val, ok := resPresets["count"]; ok {
		if v, ok := val.(*firestorepb.Value); ok {
			presets = v.GetIntegerValue()
		} else if v, ok := val.(int64); ok {
			presets = v
		}
	}

	// 3. Most Recent Update
	var last time.Time
	iter := coll.OrderBy("last_updated", firestore.Desc).Limit(1).Documents(ctx)
	doc, err := iter.Next()
	if err == nil {
		var loc Location
		if err := doc.DataTo(&loc); err == nil {
			last = loc.LastUpdated
		}
	} else if err != iterator.Done {
		log.Printf("Warning: failed to get last updated: %v", err)
	}

	return &Stats{
		TotalLocations: total,
		Presets:        presets,
		UserGenerated:  total - presets,
		LastUpdated:    last,
	}, nil
}

// ListLocations returns a list of locations, optionally filtered and limited.
// filterType: "all", "preset", "user"
func (c *Client) ListLocations(ctx context.Context, limit int, filterType string) ([]Location, error) {
	query := c.fs.Collection("locations").OrderBy("last_updated", firestore.Desc)

	switch filterType {
	case "preset":
		query = query.Where("is_preset", "==", true)
	case "user":
		query = query.Where("is_preset", "==", false)
	}

	if limit > 0 {
		query = query.Limit(limit)
	}

	iter := query.Documents(ctx)
	var locs []Location
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var l Location
		if err := doc.DataTo(&l); err != nil {
			log.Printf("Skipping unparseable doc %s: %v", doc.Ref.ID, err)
			continue
		}
		locs = append(locs, l)
	}
	return locs, nil
}
