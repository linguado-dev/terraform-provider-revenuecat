package mockrevenuecat

import (
	"net/http"
)

// routeProjects dispatches everything under /v2/projects.
//
// segments is the path after "projects", so:
//
//	[]                                    -> list projects
//	[projectID]                           -> read one project
//	[projectID, "apps"]                   -> collection
//	[projectID, "apps", appID]            -> item
//	[projectID, "entitlements", id, "actions", "attach_products"]
func (s *Server) routeProjects(w http.ResponseWriter, r *http.Request, segments []string) {
	if len(segments) == 0 {
		if r.Method != http.MethodGet {
			s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "projects are read-only")
			return
		}
		s.listEnvelope(w, r, "/v2/projects", s.renderAll("project", nil))
		return
	}

	projectID := segments[0]

	if len(segments) == 1 {
		if r.Method != http.MethodGet {
			s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "projects are read-only")
			return
		}
		project, ok := s.store.get("project", "", projectID)
		if !ok {
			s.notFound(w, "project")
			return
		}
		s.writeJSON(w, http.StatusOK, renderProject(project))
		return
	}

	// Every collection below lives inside a project, so an unknown project is
	// reported before anything else is considered.
	if _, ok := s.store.get("project", "", projectID); !ok {
		s.notFound(w, "project")
		return
	}

	collection := segments[1]
	rest := segments[2:]

	switch collection {
	case "apps":
		// /apps/<id>/public_api_keys lists the app's SDK keys.
		if len(rest) == 2 && rest[1] == "public_api_keys" {
			if r.Method != http.MethodGet {
				s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "public API keys are read-only")
				return
			}
			app, ok := s.store.get("app", projectID, rest[0])
			if !ok {
				s.notFound(w, "app")
				return
			}
			s.listEnvelope(w, r, "/v2/projects/"+projectID+"/apps/"+app.ID+"/public_api_keys",
				[]map[string]any{renderPublicAPIKey(app)})
			return
		}
		s.routeCollection(w, r, collectionSpec{
			kind:           "app",
			projectID:      projectID,
			basePath:       "/v2/projects/" + projectID + "/apps",
			render:         renderApp,
			create:         appFields,
			update:         appUpdateFields,
			validateCreate: validateAppCreate,
		}, rest)

	case "products":
		if len(rest) >= 2 && (rest[1] == "prices" || rest[1] == "test_store_prices") {
			s.routeProductPrices(w, r, projectID, rest)
			return
		}
		s.routeCollection(w, r, collectionSpec{
			kind:           "product",
			projectID:      projectID,
			basePath:       "/v2/projects/" + projectID + "/products",
			render:         renderProduct,
			create:         productFields,
			update:         nil, // RevenueCat exposes no product update endpoint
			validateCreate: validateProductCreate,
		}, rest)

	case "entitlements":
		s.routeEntitlements(w, r, projectID, rest)

	case "integrations":
		if len(rest) == 0 || rest[0] != "webhooks" {
			s.notFound(w, "integration")
			return
		}
		s.routeCollection(w, r, collectionSpec{
			kind:           "webhook_integration",
			projectID:      projectID,
			basePath:       "/v2/projects/" + projectID + "/integrations/webhooks",
			render:         renderWebhook,
			create:         webhookFields,
			update:         webhookFields,
			validateCreate: validateWebhookCreate,
		}, rest[1:])

	case "offerings":
		s.routeOfferings(w, r, projectID, rest)

	case "packages":
		s.routePackages(w, r, projectID, rest)

	default:
		s.notFound(w, "collection "+collection)
	}
}

// collectionSpec describes a plain CRUD collection.
type collectionSpec struct {
	kind      string
	projectID string
	basePath  string

	// render turns a stored object into its API representation.
	render func(*object) map[string]any

	// renderWrite renders create and update responses. Nil means render.
	renderWrite func(*object) map[string]any

	// create maps a create request body onto stored fields.
	create func(body map[string]any) map[string]any

	// update maps an update request body onto changed fields. A nil update
	// means the collection does not support updates.
	update func(body map[string]any) map[string]any

	// validateCreate rejects a create body the real API would 400 on, before
	// create ever runs. copyFields-based create funcs silently drop anything
	// they don't recognize, so without this a body missing a required nested
	// object (app) or carrying one the API disallows (offering's is_current
	// on create) would succeed here and only fail against the real service —
	// which is exactly how both of those bugs shipped once already.
	validateCreate func(body map[string]any) *validationError

	// validateUpdate is validateCreate's counterpart for the update body —
	// several resources accept a different, narrower field set on update than
	// on create (an entitlement's or package's lookup_key, for instance).
	validateUpdate func(body map[string]any) *validationError

	// match optionally narrows which stored objects belong to this collection.
	match func(*object) bool
}

func (spec collectionSpec) writeRenderer() func(*object) map[string]any {
	if spec.renderWrite != nil {
		return spec.renderWrite
	}
	return spec.render
}

// validationError is a 400 the mock returns instead of running create, for a
// request body shape the real API rejects.
type validationError struct {
	code    string
	message string
}

func (s *Server) routeCollection(w http.ResponseWriter, r *http.Request, spec collectionSpec, segments []string) {
	switch {
	case len(segments) == 0:
		switch r.Method {
		case http.MethodGet:
			s.listEnvelope(w, r, spec.basePath, s.renderAllScoped(spec))
		case http.MethodPost:
			body, err := decode(r)
			if err != nil {
				s.writeError(w, http.StatusBadRequest, "invalid_body", err.Error())
				return
			}
			if spec.validateCreate != nil {
				if verr := spec.validateCreate(body); verr != nil {
					s.writeError(w, http.StatusBadRequest, verr.code, verr.message)
					return
				}
			}
			created := s.store.create(spec.kind, spec.projectID, spec.create(body))
			s.writeJSON(w, http.StatusCreated, spec.writeRenderer()(created))
		default:
			s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not supported here")
		}

	case len(segments) == 1:
		id := segments[0]
		switch r.Method {
		case http.MethodGet:
			obj, ok := s.store.get(spec.kind, spec.projectID, id)
			if !ok {
				s.notFound(w, spec.kind)
				return
			}
			s.writeJSON(w, http.StatusOK, spec.render(obj))

		case http.MethodPost:
			if spec.update == nil {
				s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", spec.kind+" cannot be updated")
				return
			}
			body, err := decode(r)
			if err != nil {
				s.writeError(w, http.StatusBadRequest, "invalid_body", err.Error())
				return
			}
			if spec.validateUpdate != nil {
				if verr := spec.validateUpdate(body); verr != nil {
					s.writeError(w, http.StatusBadRequest, verr.code, verr.message)
					return
				}
			}
			updated, ok := s.store.update(spec.kind, spec.projectID, id, spec.update(body))
			if !ok {
				s.notFound(w, spec.kind)
				return
			}
			s.writeJSON(w, http.StatusOK, spec.writeRenderer()(updated))

		case http.MethodDelete:
			if !s.store.delete(spec.kind, spec.projectID, id) {
				s.notFound(w, spec.kind)
				return
			}
			w.WriteHeader(http.StatusNoContent)

		default:
			s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not supported here")
		}

	default:
		s.notFound(w, "endpoint")
	}
}

func (s *Server) routeEntitlements(w http.ResponseWriter, r *http.Request, projectID string, segments []string) {
	spec := collectionSpec{
		kind:           "entitlement",
		projectID:      projectID,
		basePath:       "/v2/projects/" + projectID + "/entitlements",
		render:         renderEntitlement,
		create:         entitlementFields,
		update:         entitlementFields,
		validateCreate: validateEntitlementCreate,
		validateUpdate: validateEntitlementUpdate,
	}

	// /entitlements/<id>/products and /entitlements/<id>/actions/<action>
	if len(segments) >= 2 {
		s.routeAttachments(w, r, "entitlement", projectID, segments, renderProduct)
		return
	}

	s.routeCollection(w, r, spec, segments)
}

func (s *Server) routeOfferings(w http.ResponseWriter, r *http.Request, projectID string, segments []string) {
	spec := collectionSpec{
		kind:           "offering",
		projectID:      projectID,
		basePath:       "/v2/projects/" + projectID + "/offerings",
		render:         renderOffering,
		create:         offeringFields,
		update:         offeringFields,
		validateCreate: validateOfferingCreate,
	}

	// /offerings/<id>/packages is the packages collection scoped to an offering.
	if len(segments) >= 2 && segments[1] == "packages" {
		offeringID := segments[0]
		if _, ok := s.store.get("offering", projectID, offeringID); !ok {
			s.notFound(w, "offering")
			return
		}

		packageSpec := collectionSpec{
			kind:      "package",
			projectID: projectID,
			basePath:  "/v2/projects/" + projectID + "/offerings/" + offeringID + "/packages",
			render:    renderPackage,
			create: func(body map[string]any) map[string]any {
				fields := packageFields(body)
				fields["offering_id"] = offeringID
				// The real create endpoint does not reliably honor a requested
				// position — observed returning 1 for a create request that sent
				// 2. Mirror that here (always 1 on create, regardless of what was
				// requested) so the provider's Create() is forced through the
				// same follow-up-update self-heal it needs against the real API.
				if !s.options.StalePackagePositions {
					fields["position"] = float64(1)
				}
				return fields
			},
			renderWrite:    s.packageWriteRenderer(),
			update:         packageFields,
			validateCreate: validatePackageCreate,
			validateUpdate: validatePackageUpdate,
			match: func(obj *object) bool {
				return obj.Fields["offering_id"] == offeringID
			},
		}
		s.routeCollection(w, r, packageSpec, segments[2:])
		return
	}

	s.routeCollection(w, r, spec, segments)
}

func (s *Server) routePackages(w http.ResponseWriter, r *http.Request, projectID string, segments []string) {
	// /packages/<id>/products and /packages/<id>/actions/<action>
	if len(segments) >= 2 {
		s.routeAttachments(w, r, "package", projectID, segments, renderProduct)
		return
	}

	s.routeCollection(w, r, collectionSpec{
		kind:           "package",
		projectID:      projectID,
		basePath:       "/v2/projects/" + projectID + "/packages",
		render:         renderPackage,
		renderWrite:    s.packageWriteRenderer(),
		create:         packageFields,
		update:         packageFields,
		validateCreate: validatePackageCreate,
		validateUpdate: validatePackageUpdate,
	}, segments)
}

// packageWriteRenderer returns the stale renderer when StalePackagePositions
// is set, and nil (plain renderPackage) otherwise.
func (s *Server) packageWriteRenderer() func(*object) map[string]any {
	if !s.options.StalePackagePositions {
		return nil
	}
	return func(obj *object) map[string]any {
		rendered := renderPackage(obj)
		rendered["position"] = float64(1)
		return rendered
	}
}

// routeAttachments serves the attached-product listing and the attach and
// detach actions for an entitlement or a package.
func (s *Server) routeAttachments(
	w http.ResponseWriter,
	r *http.Request,
	kind, projectID string,
	segments []string,
	renderProductObject func(*object) map[string]any,
) {
	parentID := segments[0]
	if _, ok := s.store.get(kind, projectID, parentID); !ok {
		s.notFound(w, kind)
		return
	}

	switch {
	case len(segments) == 2 && segments[1] == "products":
		if r.Method != http.MethodGet {
			s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not supported here")
			return
		}

		items := []map[string]any{}
		for _, entry := range s.store.attached(kind, parentID) {
			product, ok := s.store.get("product", "", entry.ProductID)
			if !ok {
				// A product deleted while still attached is dropped rather
				// than reported, matching how a real service would stop
				// listing it.
				continue
			}

			rendered := renderProductObject(product)
			if kind == "package" {
				// A package's products carry the criteria they were attached
				// under, nested alongside the product.
				items = append(items, map[string]any{
					"product_id":           entry.ProductID,
					"eligibility_criteria": entry.EligibilityCriteria,
					"product":              rendered,
				})
				continue
			}
			items = append(items, rendered)
		}

		base := "/v2/projects/" + projectID + "/" + kind + "s/" + parentID + "/products"
		s.listEnvelope(w, r, base, items)

	case len(segments) == 3 && segments[1] == "actions":
		if r.Method != http.MethodPost {
			s.writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", r.Method+" is not supported here")
			return
		}

		body, err := decode(r)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "invalid_body", err.Error())
			return
		}

		switch segments[2] {
		case "attach_products":
			if kind == "package" {
				if verr := validatePackageAttachProducts(body); verr != nil {
					s.writeError(w, http.StatusBadRequest, verr.code, verr.message)
					return
				}
			}
			s.store.attach(kind, parentID, attachmentsFromBody(body))
		case "detach_products":
			s.store.detach(kind, parentID, productIDsFromBody(body))
		default:
			s.notFound(w, "action "+segments[2])
			return
		}

		s.writeJSON(w, http.StatusOK, map[string]any{"object": kind, "id": parentID})

	default:
		s.notFound(w, "endpoint")
	}
}

// renderAll renders every object of a kind.
func (s *Server) renderAll(kind string, match func(*object) bool) []map[string]any {
	objects := s.store.list(kind, match)

	items := make([]map[string]any, 0, len(objects))
	for _, obj := range objects {
		switch kind {
		case "project":
			items = append(items, renderProject(obj))
		default:
			items = append(items, renderGeneric(obj))
		}
	}
	return items
}

// renderAllScoped renders every object belonging to a collection.
func (s *Server) renderAllScoped(spec collectionSpec) []map[string]any {
	objects := s.store.list(spec.kind, func(obj *object) bool {
		if obj.ProjectID != spec.projectID {
			return false
		}
		if spec.match != nil {
			return spec.match(obj)
		}
		return true
	})

	items := make([]map[string]any, 0, len(objects))
	for _, obj := range objects {
		items = append(items, spec.render(obj))
	}
	return items
}
