# Data pipeline and demo for the point server example.
#
#   make data   # fetch the Thünen tree species map (Zenodo, ~410 MB)
#   make demo   # serve it with the Leaflet map on http://localhost:8080/
#
# To reuse a local copy instead of downloading:
#   make data TREE_SPECIES_LOCAL=/path/to/dominantTreeSpeciesGER2022_CC_COG.tif

ADDR ?= :8080
TREE_COG = data/dominantTreeSpeciesGER2022_CC_COG.tif
TREE_LEGEND = data/dominant-tree-species-2022.legend.json

.PHONY: data demo test

data: $(TREE_COG)

$(TREE_COG):
	TREE_SPECIES_LOCAL="$(TREE_SPECIES_LOCAL)" sh data/fetch-tree-species.sh

demo: data
	go run . -addr $(ADDR) -layer trees=$(TREE_COG),$(TREE_LEGEND)

test:
	go test ./...
