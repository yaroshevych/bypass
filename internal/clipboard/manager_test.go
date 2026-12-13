package clipboard

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memoryDriver struct {
	mu             sync.Mutex
	value          []byte
	readErr        error
	writeErr       error
	writeThenError bool
	onWriteError   []byte
	writes         int
}

type observingWipeDriver struct {
	writeInput []byte
	readOutput []byte
}

func (d *observingWipeDriver) Write(_ context.Context, value []byte) error {
	if len(value) > 0 {
		d.writeInput = value
	}
	return nil
}

func (d *observingWipeDriver) Read(context.Context) ([]byte, error) {
	return d.readOutput, nil
}

func TestManagerWipesOwnedAndTemporarySecretBuffers(t *testing.T) {
	driver := &observingWipeDriver{readOutput: []byte("synthetic secret")}
	manager := New(driver)
	if err := manager.Copy(context.Background(), []byte("synthetic secret"), time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	owned := manager.owned
	if !bytes.Equal(driver.writeInput, make([]byte, len(driver.writeInput))) {
		t.Fatal("temporary clipboard write buffer was not wiped")
	}
	if err := manager.Clear(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(owned, make([]byte, len(owned))) {
		t.Fatal("owned clipboard buffer was not wiped")
	}
	if !bytes.Equal(driver.readOutput, make([]byte, len(driver.readOutput))) {
		t.Fatal("temporary clipboard read buffer was not wiped")
	}
}

func (d *memoryDriver) Write(_ context.Context, value []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.writes++
	if d.writeErr != nil && !d.writeThenError {
		if d.onWriteError != nil {
			clear(d.value)
			d.value = bytes.Clone(d.onWriteError)
		}
		return d.writeErr
	}
	clear(d.value)
	d.value = bytes.Clone(value)
	if d.writeErr != nil {
		return d.writeErr
	}
	return nil
}

func (d *memoryDriver) Read(context.Context) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.readErr != nil {
		return nil, d.readErr
	}
	return bytes.Clone(d.value), nil
}

func (d *memoryDriver) external(value []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.value)
	d.value = bytes.Clone(value)
}

func (d *memoryDriver) snapshot() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return bytes.Clone(d.value)
}

func TestClearPreservesClipboardWhenAnotherAppReplacesValue(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	secret := []byte("copied secret")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := manager.Copy(context.Background(), secret, now, time.Second); err != nil {
		t.Fatal(err)
	}
	clear(secret)
	driver.external([]byte("external value"))
	if err := manager.Clear(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := string(driver.snapshot()); got != "external value" {
		t.Fatalf("Clear replaced unrelated clipboard value: %q", got)
	}
	if manager.hasOwned || len(manager.owned) != 0 || !manager.expires.IsZero() {
		t.Fatal("Clear retained ownership state")
	}
}

func TestExpireUsesInjectedTimeAndNewCopyResetsTimeout(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := manager.Copy(context.Background(), []byte("first"), now, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := manager.Copy(context.Background(), []byte("second"), now.Add(4*time.Second), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if expired, err := manager.Expire(context.Background(), now.Add(6*time.Second)); err != nil || expired {
		t.Fatalf("Expire before reset timeout = %v, %v", expired, err)
	}
	if got := string(driver.snapshot()); got != "second" {
		t.Fatalf("new copy was not retained: %q", got)
	}
	if expired, err := manager.Expire(context.Background(), now.Add(13*time.Second)); err != nil || expired {
		t.Fatalf("Expire before deadline = %v, %v", expired, err)
	}
	if expired, err := manager.Expire(context.Background(), now.Add(14*time.Second)); err != nil || !expired {
		t.Fatalf("Expire at deadline = %v, %v", expired, err)
	}
	if got := driver.snapshot(); len(got) != 0 {
		t.Fatalf("owned clipboard was not cleared: %q", got)
	}
}

func TestCopyOwnsPrivateCloneAndRejectsInvalidTimeout(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	value := []byte("private")
	if err := manager.Copy(context.Background(), value, time.Now(), time.Second); err != nil {
		t.Fatal(err)
	}
	value[0] = 'X'
	if string(manager.owned) != "private" {
		t.Fatal("manager retained caller-owned mutable bytes")
	}
	if err := manager.Copy(context.Background(), value, time.Now(), 0); err == nil {
		t.Fatal("Copy accepted a non-positive timeout")
	}
}

func TestClearDropsOwnedStateEvenWhenDriverFails(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	if err := manager.Copy(context.Background(), []byte("owned"), time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	driver.readErr = errors.New("private driver diagnostic")
	if err := manager.Clear(context.Background()); err == nil {
		t.Fatal("Clear hid a driver failure")
	}
	if manager.hasOwned || len(manager.owned) != 0 || !manager.expires.IsZero() {
		t.Fatal("Clear failure retained owned secret state")
	}
	if got := string(driver.snapshot()); got != "owned" {
		t.Fatalf("failed Clear changed clipboard: %q", got)
	}
}

func TestUnavailableDriverReturnsSanitizedErrors(t *testing.T) {
	driver := unavailableDriver{}
	if err := driver.Write(context.Background(), []byte("do not leak")); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Write error = %v", err)
	}
	if _, err := driver.Read(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Read error = %v", err)
	}
}

func TestManagerMethodsAreConcurrentSafe(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	now := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			value := []byte{byte('a' + i)}
			_ = manager.Copy(context.Background(), value, now.Add(time.Duration(i)*time.Millisecond), time.Second)
			_, _ = manager.Expire(context.Background(), now.Add(time.Duration(i)*time.Second))
			_ = manager.Clear(context.Background())
		}(i)
	}
	wg.Wait()
	if err := manager.Clear(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCanceledCopyDoesNotReachDriverAndCanceledClearDropsOwnership(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := manager.Copy(ctx, []byte("never copied"), time.Now(), time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Copy error = %v", err)
	}
	if driver.writes != 0 || manager.hasOwned {
		t.Fatal("canceled Copy reached the driver or stored ownership")
	}
	if err := manager.Copy(context.Background(), []byte("owned"), time.Now(), time.Second); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if err := manager.Clear(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Clear error = %v", err)
	}
	if manager.hasOwned || len(manager.owned) != 0 {
		t.Fatal("canceled Clear retained owned bytes")
	}
	if got := string(driver.snapshot()); got != "owned" {
		t.Fatalf("canceled Clear touched clipboard: %q", got)
	}
}

func TestFailedCopyConditionallyCleansAttemptedValueWithoutClearingExternalValue(t *testing.T) {
	driver := &memoryDriver{writeErr: errors.New("write failed"), writeThenError: true}
	manager := New(driver)
	if err := manager.Copy(context.Background(), []byte("attempted secret"), time.Now(), time.Second); err == nil {
		t.Fatal("Copy hid a driver failure")
	}
	if got := driver.snapshot(); len(got) != 0 {
		t.Fatalf("manager did not conditionally clean attempted value: %q", got)
	}
	driver.writeErr = nil
	if err := manager.Clear(context.Background()); err != nil || manager.hasOwned {
		t.Fatalf("cleanup state after a failed cleanup write = %v, %v", manager.hasOwned, err)
	}

	driver = &memoryDriver{writeErr: errors.New("write failed"), onWriteError: []byte("external value")}
	manager = New(driver)
	if err := manager.Copy(context.Background(), []byte("attempted secret"), time.Now(), time.Second); err == nil {
		t.Fatal("Copy hid a driver failure")
	}
	if got := string(driver.snapshot()); got != "external value" {
		t.Fatalf("failed Copy cleared unrelated clipboard value: %q", got)
	}
	if driver.writes != 1 {
		t.Fatalf("failed Copy wrote to clipboard %d times; cleanup should not write after mismatch", driver.writes)
	}
}

func TestAmbiguousFailedCopyExpiresAfterVerificationReadRecovers(t *testing.T) {
	driver := &memoryDriver{writeErr: errors.New("write timed out"), writeThenError: true, readErr: errors.New("read timed out")}
	manager := New(driver)
	now := time.Now()
	if err := manager.CopySensitive(context.Background(), []byte("attempted secret"), now, time.Second); err == nil {
		t.Fatal("CopySensitive hid the write failure")
	}
	if len(manager.uncertain) == 0 {
		t.Fatal("ambiguous write was not retained for cleanup")
	}
	driver.readErr = nil
	driver.writeErr = nil
	if expired, err := manager.Expire(context.Background(), now.Add(time.Second)); err != nil || !expired {
		t.Fatalf("Expire after verification recovered = %v, %v", expired, err)
	}
	if got := driver.snapshot(); len(got) != 0 {
		t.Fatalf("timeout cleanup left attempted value behind: %q", got)
	}
}

func TestAmbiguousFailedCopyPreservesPriorOwnershipAndExternalClipboard(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	now := time.Now()
	if err := manager.Copy(context.Background(), []byte("prior owned"), now, time.Minute); err != nil {
		t.Fatal(err)
	}
	driver.writeErr = errors.New("write timed out")
	driver.writeThenError = true
	driver.readErr = errors.New("read timed out")
	if err := manager.Copy(context.Background(), []byte("attempted secret"), now.Add(time.Second), time.Minute); err == nil {
		t.Fatal("ambiguous write failure was hidden")
	}
	if string(manager.owned) != "prior owned" || len(manager.uncertain) == 0 {
		t.Fatal("ambiguous write replaced prior ownership state")
	}
	driver.readErr = nil
	driver.external([]byte("unrelated user copy"))
	if err := manager.Clear(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := string(driver.snapshot()); got != "unrelated user copy" {
		t.Fatalf("cleanup replaced unrelated clipboard value: %q", got)
	}
}

func TestAmbiguousFailureDoesNotExtendPreviousDeadline(t *testing.T) {
	driver := &memoryDriver{}
	manager := New(driver)
	now := time.Now()
	if err := manager.Copy(context.Background(), []byte("first"), now, time.Minute); err != nil {
		t.Fatal(err)
	}
	driver.writeErr, driver.readErr = context.DeadlineExceeded, context.DeadlineExceeded
	if err := manager.Copy(context.Background(), []byte("second"), now.Add(time.Second), time.Minute); !errors.Is(err, ErrUnverifiedCopy) {
		t.Fatal("missing ambiguous copy warning")
	}
	driver.writeErr, driver.readErr = nil, nil
	if expired, err := manager.Expire(context.Background(), now.Add(time.Minute)); err != nil || !expired || len(driver.snapshot()) != 0 {
		t.Fatal("the first copy survived its original deadline")
	}
}
