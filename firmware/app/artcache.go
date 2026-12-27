package main

// ArtCache keeps the last few album covers HA sent, by id, so the UI can show
// a prefetched cover (next track, another player) at once.
type ArtCache struct {
	max   int
	order []uint32 // least recently stored first
	art   map[uint32][]byte
}

// ArtCacheSize is how many covers the Car Thing keeps. HA mirrors this number
// to know which ids it no longer has to resend.
const ArtCacheSize = 16

func NewArtCache(max int) *ArtCache {
	return &ArtCache{max: max, art: map[uint32][]byte{}}
}

func (c *ArtCache) Put(id uint32, jpeg []byte) {
	if id == 0 {
		return
	}
	if _, ok := c.art[id]; ok {
		c.remove(id)
	}
	c.art[id] = jpeg
	c.order = append(c.order, id)
	for len(c.order) > c.max {
		delete(c.art, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *ArtCache) Get(id uint32) []byte { return c.art[id] }

func (c *ArtCache) Clear() {
	c.order = nil
	c.art = map[uint32][]byte{}
}

func (c *ArtCache) remove(id uint32) {
	for i, v := range c.order {
		if v == id {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}
