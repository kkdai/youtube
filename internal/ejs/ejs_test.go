package ejs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// syntheticPlayer is a minimal hand-written JS IIFE that satisfies yt-dlp/ejs's
// AST extractor: it reverses n and reverses+drops-first-char on s.
const syntheticPlayer = `(function(){
  function FakeURL(u){this.p={};}
  FakeURL.prototype.set=function(k,v){this.p[k]=v;};
  FakeURL.prototype.get=function(k){return this.p[k];};
  FakeURL.prototype.clone=function(){return this;};
  FakeURL.prototype.decipher=function(){
    if(this.p.n){this.p.n=this.p.n.split("").reverse().join("");}
    if(this.p.s){this.p.s=this.p.s.split("").reverse().join("").slice(1);}
  };
  function buildURL(raw, sp, sig){
    var u=new FakeURL(raw);
    u.set("alr","yes");
    if(sig!==undefined){u.set(sp,sig);}
    return u;
  }
}).call(this);`

const unchangedNPlayer = `(function(){
  function FakeURL(u){this.p={};}
  FakeURL.prototype.set=function(k,v){this.p[k]=v;};
  FakeURL.prototype.get=function(k){return this.p[k];};
  FakeURL.prototype.clone=function(){return this;};
  FakeURL.prototype.decipher=function(){};
  function buildURL(raw, sp, sig){
    var u=new FakeURL(raw);
    u.set("alr","yes");
    if(sig!==undefined){u.set(sp,sig);}
    return u;
  }
}).call(this);`

const infiniteLoopPlayer = `(function(){
  function FakeURL(u){this.p={};}
  FakeURL.prototype.set=function(k,v){this.p[k]=v;};
  FakeURL.prototype.get=function(k){return this.p[k];};
  FakeURL.prototype.clone=function(){return this;};
  FakeURL.prototype.decipher=function(){
    while(true){}
  };
  function buildURL(raw, sp, sig){
    var u=new FakeURL(raw);
    u.set("alr","yes");
    if(sig!==undefined){u.set(sp,sig);}
    return u;
  }
}).call(this);`

func TestSyntheticPlayerPreprocessAndSolve(t *testing.T) {
	ctx := context.Background()
	player, err := Preprocess(ctx, []byte(syntheticPlayer))
	require.NoError(t, err)
	require.NotNil(t, player)

	// Both n and sig
	nOut, sigOut, err := player.Solve(ctx, "abc123", "abcdef")
	require.NoError(t, err)
	require.Equal(t, "321cba", nOut)
	require.Equal(t, "edcba", sigOut)

	// Only n (sig empty -> skipped)
	nOut, sigOut, err = player.Solve(ctx, "hello", "")
	require.NoError(t, err)
	require.Equal(t, "olleh", nOut)
	require.Empty(t, sigOut)

	// Only sig (n empty -> skipped)
	nOut, sigOut, err = player.Solve(ctx, "", "xyz9")
	require.NoError(t, err)
	require.Empty(t, nOut)
	require.Equal(t, "zyx", sigOut)

	// Both empty -> no-op
	nOut, sigOut, err = player.Solve(ctx, "", "")
	require.NoError(t, err)
	require.Empty(t, nOut)
	require.Empty(t, sigOut)
}

func TestPreprocessErrorsNotCached(t *testing.T) {
	ctx := context.Background()

	_, err := Preprocess(ctx, nil)
	require.Error(t, err)

	_, err = Preprocess(ctx, []byte("not valid javascript {{{"))
	require.Error(t, err)

	_, err = Preprocess(ctx, []byte("var x = 1; var y = 2; var z = 3;"))
	require.Error(t, err)

	// Verify errors are not cached in playerCache.
	cache := newPlayerCache(4)
	var calls atomic.Int32
	_, err = cache.getOrPreprocess(ctx, []byte("bad"), func(context.Context, []byte) (*Player, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("boom")
		}
		return &Player{preprocessed: "ok"}, nil
	})
	require.Error(t, err)

	p, err := cache.getOrPreprocess(ctx, []byte("bad"), func(context.Context, []byte) (*Player, error) {
		calls.Add(1)
		return &Player{preprocessed: "ok"}, nil
	})
	require.NoError(t, err)
	require.NotNil(t, p)
	require.Equal(t, int32(2), calls.Load())
}

func TestSolveUnchangedNReturnsError(t *testing.T) {
	ctx := context.Background()
	player, err := Preprocess(ctx, []byte(unchangedNPlayer))
	require.NoError(t, err)

	nOut, _, err := player.Solve(ctx, "same-value", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unchanged")
	require.Empty(t, nOut)
}

func TestSolveNilPlayerReturnsError(t *testing.T) {
	var p *Player
	_, _, err := p.Solve(context.Background(), "abc", "")
	require.Error(t, err)
}

func TestSolveContextCancelInterruptsVM(t *testing.T) {
	player, err := Preprocess(context.Background(), []byte(infiniteLoopPlayer))
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, _, err = player.Solve(ctx, "abc", "")
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, elapsed, 2*time.Second, "cancelled solve should return promptly via vm.Interrupt")
}

func TestPreprocessConcurrentDeduplicationAndCancellation(t *testing.T) {
	cache := newPlayerCache(4)
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	work := func(ctx context.Context, _ []byte) (*Player, error) {
		runs.Add(1)
		close(started)
		select {
		case <-release:
			return &Player{preprocessed: "done"}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	// Start caller 1 (will be cancelled) and caller 2 (must still succeed).
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	ctx2 := context.Background()

	var (
		wg   sync.WaitGroup
		err1 error
		p2   *Player
		err2 error
		js   = []byte("same-player-js")
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err1 = cache.getOrPreprocess(ctx1, js, work)
	}()

	<-started

	// Join caller 2 while caller 1 is in flight.
	wg.Add(1)
	go func() {
		defer wg.Done()
		p2, err2 = cache.getOrPreprocess(ctx2, js, work)
	}()

	// Wait until caller 2 has registered as a waiter.
	require.Eventually(t, func() bool {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		for _, c := range cache.inflight {
			if c.waiters == 2 {
				return true
			}
		}
		return false
	}, time.Second, 5*time.Millisecond)

	// Cancel caller 1; it must return promptly without cancelling the shared work.
	cancel1()

	// Release work; caller 2 must succeed.
	close(release)
	wg.Wait()

	require.ErrorIs(t, err1, context.Canceled)
	require.NoError(t, err2)
	require.NotNil(t, p2)
	require.Equal(t, int32(1), runs.Load(), "concurrent callers must preprocess only once")
}

func TestPreprocessLoneCallerCancelStopsWork(t *testing.T) {
	cache := newPlayerCache(4)
	started := make(chan struct{})
	workCancelled := make(chan struct{})

	work := func(ctx context.Context, _ []byte) (*Player, error) {
		close(started)
		<-ctx.Done()
		close(workCancelled)
		return nil, ctx.Err()
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := cache.getOrPreprocess(ctx, []byte("lone-player"), work)
		errCh <- err
	}()

	<-started
	cancel()

	require.ErrorIs(t, <-errCh, context.Canceled)
	select {
	case <-workCancelled:
	case <-time.After(time.Second):
		t.Fatal("expected lone-caller cancellation to cancel underlying work")
	}
}

func TestCacheEvictionBound(t *testing.T) {
	cache := newPlayerCache(2)
	var runs atomic.Int32
	work := func(_ context.Context, js []byte) (*Player, error) {
		runs.Add(1)
		return &Player{preprocessed: string(js)}, nil
	}

	for _, s := range []string{"p1", "p2", "p3"} {
		_, err := cache.getOrPreprocess(context.Background(), []byte(s), work)
		require.NoError(t, err)
	}
	require.Equal(t, int32(3), runs.Load())

	// p2 and p3 should be cached; p1 should have been evicted.
	_, err := cache.getOrPreprocess(context.Background(), []byte("p2"), work)
	require.NoError(t, err)
	require.Equal(t, int32(3), runs.Load())

	_, err = cache.getOrPreprocess(context.Background(), []byte("p1"), work)
	require.NoError(t, err)
	require.Equal(t, int32(4), runs.Load())
}

func TestPreprocessAndSolveConcurrentRace(t *testing.T) {
	const goroutines = 6
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)

	for i := range goroutines {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := Preprocess(context.Background(), []byte(syntheticPlayer))
			if err != nil {
				errs <- err
				return
			}
			in := fmt.Sprintf("val%d", i)
			nOut, sigOut, err := p.Solve(context.Background(), in, "abcdef")
			if err != nil {
				errs <- err
				return
			}
			if nOut == in || sigOut != "edcba" {
				errs <- fmt.Errorf("unexpected outputs n=%q sig=%q", nOut, sigOut)
			}
		}(i)
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}
