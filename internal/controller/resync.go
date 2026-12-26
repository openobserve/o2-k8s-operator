package controller

import (
	"math/rand/v2"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
)

// resyncDue reports whether an object last written at lastSync should be written again to correct drift.
func resyncDue(lastSync *metav1.Time, interval time.Duration) bool {
	return interval > 0 && lastSync != nil && time.Since(lastSync.Time) >= interval
}

// resyncResult requeues for the next drift check, spread by up to a tenth so objects do not all resync at once.
func resyncResult(interval time.Duration) ctrl.Result {
	if interval <= 0 {
		return ctrl.Result{}
	}
	return ctrl.Result{RequeueAfter: interval + time.Duration(rand.Int64N(int64(interval)/10+1))}
}

// resyncFrom requeues for the drift check due interval after lastSync, so a reconcile between checks, such as a status
// read-back, does not push the check a whole interval later.
func resyncFrom(lastSync *metav1.Time, interval time.Duration) ctrl.Result {
	if interval <= 0 || lastSync == nil {
		return resyncResult(interval)
	}
	left := max(interval-time.Since(lastSync.Time), time.Second)
	return ctrl.Result{RequeueAfter: left + time.Duration(rand.Int64N(int64(interval)/10+1))}
}
