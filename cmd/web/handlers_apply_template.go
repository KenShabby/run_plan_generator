package main

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/KenShabby/run_plan_generator/internal/db"
	"github.com/KenShabby/run_plan_generator/internal/templates/pages"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (app *application) registerApplyTemplateRoutes(r chi.Router) {
	r.Get("/plans/{id}/apply", app.handleGetApplyTemplate)
	r.Post("/plans/{id}/apply", app.handlePostApplyTemplate)
}

func (app *application) handleGetApplyTemplate(w http.ResponseWriter, r *http.Request) {
	planID, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	userID, ok := app.getSessionUserID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	plan, err := app.queries.GetTrainingPlan(r.Context(), int32(planID))
	if err != nil {
		http.Error(w, "plan not found", http.StatusNotFound)
		return
	}
	if plan.UserID != userID {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	templates, err := app.queries.ListTemplatePlans(r.Context())
	if err != nil {
		http.Error(w, "failed to load templates", http.StatusInternalServerError)
		return
	}
	if r.Header.Get("HX-Request") == "true" {
		pages.ApplyTemplateContent(plan, templates).Render(r.Context(), w)
	} else {
		pages.ApplyTemplate(plan, templates, app.username(r)).Render(r.Context(), w)
	}
}

func (app *application) handlePostApplyTemplate(w http.ResponseWriter, r *http.Request) {
	planID, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	userID, ok := app.getSessionUserID(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	plan, err := app.queries.GetTrainingPlan(r.Context(), int32(planID))
	if err != nil {
		http.Error(w, "plan not found", http.StatusNotFound)
		return
	}
	if plan.UserID != userID {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	tmplID, err := strconv.Atoi(r.FormValue("template_id"))
	if err != nil {
		http.Error(w, "invalid template", http.StatusBadRequest)
		return
	}
	tmpl, err := app.queries.GetTemplatePlan(r.Context(), int32(tmplID))
	if err != nil {
		http.Error(w, "template not found", http.StatusNotFound)
		return
	}
	anchorDate, err := time.ParseInLocation("2006-01-02", r.FormValue("anchor_date"), time.Local)
	if err != nil {
		http.Error(w, "invalid date", http.StatusBadRequest)
		return
	}

	runs, err := app.queries.ListTemplateRunDaysByPlan(r.Context(), tmpl.ID)
	if err != nil || len(runs) == 0 {
		http.Error(w, "template has no runs", http.StatusBadRequest)
		return
	}
	lastOffset := int(runs[len(runs)-1].DayOffset) // query orders by day_offset ASC

	// "race": the template's final day lands exactly on anchor_date.
	// "start": anchor_date's week becomes template week 1.
	anchor := r.FormValue("anchor")
	var start time.Time
	if anchor == "race" {
		start = anchorDate.AddDate(0, 0, -lastOffset)
	} else {
		start = mondayOf(anchorDate)
	}
	end := start.AddDate(0, 0, lastOffset)

	if r.FormValue("mode") == "replace" {
		if err := app.queries.DeleteIncompleteRunDaysInRange(r.Context(), db.DeleteIncompleteRunDaysInRangeParams{
			PlanID: plan.ID,
			Date:   pgtype.Date{Time: start, Valid: true},
			Date_2: pgtype.Date{Time: end, Valid: true},
		}); err != nil {
			log.Printf("error clearing range: %v", err)
			http.Error(w, "failed to clear existing runs", http.StatusInternalServerError)
			return
		}
	}

	if err := app.copyTemplateRuns(r.Context(), tmpl, runs, plan.ID, start, anchor == "race"); err != nil {
		log.Printf("error applying template: %v", err)
		http.Error(w, "failed to apply template", http.StatusInternalServerError)
		return
	}

	// Stretch the plan's date range if the template poked outside it.
	newStart, newEnd := plan.StartDate.Time, plan.EndDate.Time
	if start.Before(newStart) {
		newStart = start
	}
	if end.After(newEnd) {
		newEnd = end
	}
	if _, err := app.queries.UpdateTrainingPlan(r.Context(), db.UpdateTrainingPlanParams{
		ID:           plan.ID,
		Name:         plan.Name,
		Description:  plan.Description,
		PlanType:     plan.PlanType,
		DistanceUnit: plan.DistanceUnit,
		StartDate:    pgtype.Date{Time: newStart, Valid: true},
		EndDate:      pgtype.Date{Time: newEnd, Valid: true},
		TemplateID:   plan.TemplateID, // leave as-is; applying ≠ "this plan IS that template"
	}); err != nil {
		log.Printf("error updating plan dates: %v", err)
	}

	http.Redirect(w, r, fmt.Sprintf("/plans/%d", plan.ID), http.StatusSeeOther)
}
