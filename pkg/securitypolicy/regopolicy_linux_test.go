//go:build linux && rego
// +build linux,rego

package securitypolicy

import (
	_ "embed"

	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/quick"

	specInternal "github.com/Microsoft/hcsshim/internal/guest/spec"
	"github.com/Microsoft/hcsshim/internal/guestpath"
	rpi "github.com/Microsoft/hcsshim/internal/regopolicyinterpreter"
	oci "github.com/opencontainers/runtime-spec/specs-go"

	"github.com/Microsoft/cosesign1go/pkg/cosesign1"
)

const testOSType = "linux"

func Test_MarshalRego_Policy(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		p.externalProcesses = generateExternalProcesses(testRand)
		for _, process := range p.externalProcesses {
			// arbitrary environment variable rules for external
			// processes are not currently handled by the config.
			process.envRules = []EnvRuleConfig{{
				Strategy: "string",
				Rule:     "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
				Required: true,
			}}
		}

		p.fragments = generateFragments(testRand, 1)

		securityPolicy := p.toPolicy()
		defaultMounts := toOCIMounts(generateMounts(testRand))
		privilegedMounts := toOCIMounts(generateMounts(testRand))

		expected := securityPolicy.marshalRego()

		containers := make([]*Container, len(p.containers))
		for i, container := range p.containers {
			containers[i] = container.toContainer()
		}

		externalProcesses := make([]ExternalProcessConfig, len(p.externalProcesses))
		for i, process := range p.externalProcesses {
			externalProcesses[i] = process.toConfig()
		}

		fragments := make([]FragmentConfig, len(p.fragments))
		for i, fragment := range p.fragments {
			fragments[i] = fragment.toConfig()
		}

		actual, err := MarshalPolicy(
			"rego",
			false,
			containers,
			externalProcesses,
			fragments,
			p.allowGetProperties,
			p.allowDumpStacks,
			p.allowRuntimeLogging,
			p.allowHostNetwork,
			p.allowEnvironmentVariableDropping,
			p.allowUnencryptedScratch,
			p.allowCapabilityDropping,
			p.allowRegistryChangesDropping,
			p.allowLogProviderDropping,
		)
		if err != nil {
			t.Error(err)
			return false
		}

		if actual != expected {
			start := -1
			end := -1
			for i := 0; i < len(actual) && i < len(expected); i++ {
				if actual[i] != expected[i] {
					if start == -1 {
						start = i
					} else if i-start >= maxDiffLength {
						end = i
						break
					}
				} else if start != -1 {
					end = i
					break
				}
			}
			start = start - 512
			if start < 0 {
				start = 0
			}
			t.Errorf(`MarshalPolicy does not create the expected Rego policy [%d-%d]: "%s" != "%s"`, start, end, actual[start:end], expected[start:end])
			return false
		}

		_, err = newRegoPolicy(expected, defaultMounts, privilegedMounts, testOSType)

		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 4, Rand: testRand}); err != nil {
		t.Errorf("Test_MarshalRego_Policy failed: %v", err)
	}
}

func Test_MarshalRego_Fragment(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		p.externalProcesses = generateExternalProcesses(testRand)
		for _, process := range p.externalProcesses {
			// arbitrary environment variable rules for external
			// processes are not currently handled by the config.
			process.envRules = []EnvRuleConfig{{
				Strategy: "string",
				Rule:     "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
				Required: true,
			}}
		}

		p.fragments = generateFragments(testRand, 1)

		fragment := p.toFragment()
		expected := fragment.marshalRego()

		containers := make([]*Container, len(p.containers))
		for i, container := range p.containers {
			containers[i] = container.toContainer()
		}

		externalProcesses := make([]ExternalProcessConfig, len(p.externalProcesses))
		for i, process := range p.externalProcesses {
			externalProcesses[i] = process.toConfig()
		}

		fragments := make([]FragmentConfig, len(p.fragments))
		for i, fragment := range p.fragments {
			fragments[i] = fragment.toConfig()
		}

		actual, err := MarshalFragment(p.namespace, p.svn, containers, externalProcesses, fragments)
		if err != nil {
			t.Error(err)
			return false
		}

		if actual != expected {
			start := -1
			end := -1
			for i := 0; i < len(actual) && i < len(expected); i++ {
				if actual[i] != expected[i] {
					if start == -1 {
						start = i
					} else if i-start >= maxDiffLength {
						end = i
						break
					}
				} else if start != -1 {
					end = i
					break
				}
			}
			t.Errorf("MarshalFragment does not create the expected Rego fragment [%d-%d]: %s != %s", start, end, actual[start:end], expected[start:end])
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 4, Rand: testRand}); err != nil {
		t.Errorf("Test_MarshalRego_Fragment failed: %v", err)
	}
}

// Verify that RegoSecurityPolicyEnforcer.EnforceDeviceMountPolicy will
// return an error when there's no matching root hash in the policy
func Test_Rego_EnforceDeviceMountPolicy_No_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		target := testDataGenerator.uniqueLayerMountTarget()
		rootHash := generateInvalidRootHash(testRand)

		err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)

		// we expect an error, not getting one means something is broken
		return assertDecisionJSONContains(t, err, rootHash, "deviceHash not found")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceDeviceMountPolicy_No_Matches failed: %v", err)
	}
}

// Verify that RegoSecurityPolicyEnforcer.EnforceDeviceMountPolicy doesn't
// return an error when there's a matching root hash in the policy
func Test_Rego_EnforceDeviceMountPolicy_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		target := testDataGenerator.uniqueLayerMountTarget()
		rootHash := selectRootHashFromConstraints(p, testRand)

		err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)

		// getting an error means something is broken
		return err == nil
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceDeviceMountPolicy_Matches failed: %v", err)
	}
}

func Test_Rego_EnforceDeviceUnmountPolicy_Removes_Device_Entries(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

		if err != nil {
			t.Error(err)
			return false
		}

		target := testDataGenerator.uniqueLayerMountTarget()
		rootHash := selectRootHashFromConstraints(p, testRand)

		err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)
		if err != nil {
			t.Errorf("unable to mount device: %v", err)
			return false
		}

		err = policy.EnforceDeviceUnmountPolicy(p.ctx, target)
		if err != nil {
			t.Errorf("unable to unmount device: %v", err)
			return false
		}

		err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)
		if err != nil {
			t.Errorf("unable to remount device: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceDeviceUnmountPolicy_Removes_Device_Entries failed: %v", err)
	}
}

func Test_Rego_EnforceDeviceUnmountPolicy_No_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Error(err)
			return false
		}

		target := testDataGenerator.uniqueLayerMountTarget()
		err = policy.EnforceDeviceUnmountPolicy(p.ctx, target)
		if !assertDecisionJSONContains(t, err, "no device at path to unmount") {
			return false
		}

		target = getScratchDiskMountTarget(testDataGenerator.uniqueContainerID())
		err = policy.EnforceRWDeviceUnmountPolicy(p.ctx, target)
		if !assertDecisionJSONContains(t, err, "no device at path to unmount") {
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceDeviceUnmountPolicy_No_Matches failed: %v", err)
	}
}

func Test_Rego_EnforceDeviceMountPolicy_Duplicate_Device_Target(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		target := testDataGenerator.uniqueLayerMountTarget()
		rootHash := selectRootHashFromConstraints(p, testRand)
		err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)
		if err != nil {
			t.Error("Valid device mount failed. It shouldn't have.")
			return false
		}

		rootHash = selectRootHashFromConstraints(p, testRand)
		err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)
		if err == nil {
			t.Error("Duplicate device mount target was allowed. It shouldn't have been.")
			return false
		}

		return assertDecisionJSONContains(t, err, "device already mounted at path")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceDeviceMountPolicy_Duplicate_Device_Target failed: %v", err)
	}
}

func Test_Rego_EnforceDeviceMountPolicy_InvalidMountTarget(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		target := testDataGenerator.uniqueRandomMountTarget()
		rootHash := selectRootHashFromConstraints(p, testRand)

		err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)

		return assertDecisionJSONContains(t, err, "mountpoint invalid")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceDeviceMountPolicy_InvalidMountTarget failed: %v", err)
	}
}

func Test_Rego_EnforceDeviceMountPolicy_InvalidMountTarget_PathTraversal(t *testing.T) {
	p := generateConstraints(testRand, 1)
	securityPolicy := p.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot make rego policy from constraints: %v", err)
		return
	}

	target := testDataGenerator.uniqueLayerMountTarget() + "/../../../../.."
	rootHash := selectRootHashFromConstraints(p, testRand)

	err = policy.EnforceDeviceMountPolicy(p.ctx, target, rootHash)

	assertDecisionJSONContains(t, err, "mountpoint invalid")
}

func deviceMountUnmountTest(t *testing.T, p *generatedConstraints, policy *regoEnforcer, mountScratchFirst, unmountScratchFirst, testDenials bool) bool {
	container := selectContainerFromContainerList(p.containers, testRand)
	containerID := testDataGenerator.uniqueContainerID()
	rotarget := testDataGenerator.uniqueLayerMountTarget()
	rwtarget := getScratchDiskMountTarget(containerID)

	var err error

	mountScratch := func() bool {
		err = policy.EnforceRWDeviceMountPolicy(p.ctx, rwtarget, true, true, "xfs")
		if err != nil {
			t.Errorf("unable to mount rw device: %v", err)
			return false
		}
		return true
	}

	mountLayer := func() bool {
		err = policy.EnforceDeviceMountPolicy(p.ctx, rotarget, container.Layers[0])
		if err != nil {
			t.Errorf("unable to mount ro device: %v", err)
			return false
		}
		return true
	}

	if mountScratchFirst {
		if !mountScratch() || !mountLayer() {
			return false
		}
	} else {
		if !mountLayer() || !mountScratch() {
			return false
		}
	}

	if testDenials {
		err = policy.EnforceRWDeviceMountPolicy(p.ctx, rwtarget, true, true, "xfs")
		if !assertDecisionJSONContains(t, err, "device already mounted at path") {
			return false
		}

		err = policy.EnforceDeviceMountPolicy(p.ctx, rotarget, container.Layers[0])
		if !assertDecisionJSONContains(t, err, "device already mounted at path") {
			return false
		}
	}

	unmountScratch := func() bool {
		err = policy.EnforceRWDeviceUnmountPolicy(p.ctx, rwtarget)
		if err != nil {
			t.Errorf("unable to unmount rw device: %v", err)
			return false
		}
		return true
	}

	unmountLayer := func() bool {
		err = policy.EnforceDeviceUnmountPolicy(p.ctx, rotarget)
		if err != nil {
			t.Errorf("unable to unmount ro device: %v", err)
			return false
		}
		return true
	}

	if unmountScratchFirst {
		if !unmountScratch() || !unmountLayer() {
			return false
		}
	} else {
		if !unmountLayer() || !unmountScratch() {
			return false
		}
	}

	if testDenials {
		err = policy.EnforceDeviceUnmountPolicy(p.ctx, rotarget)
		if !assertDecisionJSONContains(t, err, "no device at path to unmount") {
			return false
		}

		err = policy.EnforceRWDeviceUnmountPolicy(p.ctx, rwtarget)
		if !assertDecisionJSONContains(t, err, "no device at path to unmount") {
			return false
		}
	}

	return true
}

func Test_Rego_EnforceRWDeviceMountPolicy_MountAndUnmount(t *testing.T) {
	f := func(p *generatedConstraints, mountScratchFirst, unmountScratchFirst bool) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		return deviceMountUnmountTest(t, p, policy, mountScratchFirst, unmountScratchFirst, true)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceRWDeviceMountPolicy_MountAndUnmount failed: %v", err)
	}
}

func Test_Rego_EnforceRWDeviceMountPolicy_InvalidTarget(t *testing.T) {
	f := func(p *generatedConstraints, encrypted bool, ensureFileSystem bool) bool {
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		target := testDataGenerator.uniqueRandomMountTarget()
		filesystem := "xfs"

		err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, encrypted, ensureFileSystem, filesystem)

		return assertDecisionJSONContains(t, err, "mountpoint invalid")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceRWDeviceMountPolicy_Matches failed: %v", err)
	}
}

func Test_Rego_EnforceRWDeviceMountPolicy_MissingEnsureFilesystem(t *testing.T) {
	f := func(p *generatedConstraints, encrypted bool) bool {
		p.allowUnencryptedScratch = !encrypted
		securityPolicy := p.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		target := getScratchDiskMountTarget(testDataGenerator.uniqueContainerID())
		filesystem := "xfs"

		err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, encrypted, false, filesystem)

		return assertDecisionJSONContains(t, err, "ensureFilesystem must be set on rw device mounts")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 10, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceRWDeviceMountPolicy_Matches failed: %v", err)
	}
}

func Test_Rego_EnforceRWDeviceMountPolicy_DontAllowUnencrypted(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.allowUnencryptedScratch = false
	securityPolicy := p.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot make rego policy from constraints: %v", err)
		return
	}

	target := getScratchDiskMountTarget(testDataGenerator.uniqueContainerID())
	filesystem := "xfs"

	err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, false, true, filesystem)

	assertDecisionJSONContains(t, err, "unencrypted scratch not allowed, non-readonly mount request for SCSI disk must request encryption")
}

func Test_Rego_EnforceRWDeviceMountPolicy_InvalidFilesystem(t *testing.T) {
	p := generateConstraints(testRand, 1)
	securityPolicy := p.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot make rego policy from constraints: %v", err)
		return
	}

	target := getScratchDiskMountTarget(testDataGenerator.uniqueContainerID())
	dangerousFilesystems := []string{
		"9p",
		"overlay",
		"nfs",
		"cifs",
	}

	for _, filesystem := range dangerousFilesystems {
		err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, true, true, filesystem)
		assertDecisionJSONContains(t, err, "rw device mounts uses a filesystem that is not allowed")
	}
}

// Test that for an older allow all policy (api version < 0.11.0) that does not
// have rw_mount_device, the use_framework passthrough is done correctly,
// allowing enforcing rw mounts.
func Test_Rego_EnforceRWDeviceMountPolicy_Compat_0_10_0_allow_all(t *testing.T) {
	p := generateConstraints(testRand, 1)
	regoPolicy := policyWith_0_10_0_apiTestAllowAllCode
	for _, b1 := range []bool{true, false} {
		for _, b2 := range []bool{true, false} {
			policy, err := newRegoPolicy(regoPolicy, []oci.Mount{}, []oci.Mount{}, testOSType)
			if err != nil {
				t.Errorf("cannot compile rego policy: %v", err)
				return
			}

			t.Run(fmt.Sprintf("mountScratchFirst=%t, unmountScratchFirst=%t", b1, b2), func(t *testing.T) {
				deviceMountUnmountTest(t, p, policy, b1, b2, false)
			})
		}
	}
}

// Test that for an older policy (api version < 0.11.0) that does not have
// rw_mount_device, the use_framework passthrough is done correctly, allowing
// enforcing rw mounts.
func Test_Rego_EnforceRWDeviceMountPolicy_Compat_0_10_0(t *testing.T) {
	p := generateConstraints(testRand, 1)
	regoPolicy := getPolicyCode_0_10_0(p.containers[0].Layers[0], testDataGenerator.uniqueFragmentIssuer(), testDataGenerator.uniqueFragmentFeed())
	for _, b1 := range []bool{true, false} {
		for _, b2 := range []bool{true, false} {
			policy, err := newRegoPolicy(regoPolicy, []oci.Mount{}, []oci.Mount{}, testOSType)
			if err != nil {
				t.Errorf("cannot compile rego policy: %v", err)
				return
			}

			t.Run(fmt.Sprintf("mountScratchFirst=%t, unmountScratchFirst=%t", b1, b2), func(t *testing.T) {
				deviceMountUnmountTest(t, p, policy, b1, b2, true)
			})
		}
	}

	policy, err := newRegoPolicy(regoPolicy, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot compile rego policy: %v", err)
		return
	}

	// Invalid mount target
	target := testDataGenerator.uniqueRandomMountTarget()
	filesystem := "xfs"
	encrypted := true
	ensureFileSystem := true
	err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, encrypted, ensureFileSystem, filesystem)
	assertDecisionJSONContains(t, err, "mountpoint invalid")

	// Missing ensureFilesystem
	ensureFileSystem = false
	target = getScratchDiskMountTarget(testDataGenerator.uniqueContainerID())
	err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, encrypted, ensureFileSystem, filesystem)
	assertDecisionJSONContains(t, err, "ensureFilesystem must be set on rw device mounts")

	// Unencrypted scratch not allowed
	ensureFileSystem = true
	encrypted = false
	err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, encrypted, ensureFileSystem, filesystem)
	assertDecisionJSONContains(t, err, "unencrypted scratch not allowed, non-readonly mount request for SCSI disk must request encryption")
}

func Test_Rego_EnforceRWDeviceMountPolicy_OpenDoor(t *testing.T) {
	p := generateConstraints(testRand, 1)
	policy, err := newRegoPolicy(openDoorRego, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot compile open door rego policy: %v", err)
		return
	}

	deviceMountUnmountTest(t, p, policy, true, true, false)

	ensureFileSystem := false
	encrypted := false
	filesystem := "zfs"
	target := "/bin"
	err = policy.EnforceRWDeviceMountPolicy(p.ctx, target, encrypted, ensureFileSystem, filesystem)
	if err != nil {
		t.Errorf("unexpected error mounting rw device: %v", err)
	}

	err = policy.EnforceRWDeviceUnmountPolicy(p.ctx, target)
	if err != nil {
		t.Errorf("unexpected error unmounting rw device: %v", err)
	}
}

// Verify that RegoSecurityPolicyEnforcer.EnforceOverlayMountPolicy will
// return an error when there's no matching overlay targets.
func Test_Rego_EnforceOverlayMountPolicy_No_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoOverlayTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		err = tc.policy.EnforceOverlayMountPolicy(
			p.ctx, tc.containerID, tc.layers, getOverlayMountTarget(tc.containerID))

		if err == nil {
			return false
		}

		toFind := []string{"no matching containers for overlay"}
		if len(tc.layers) > 0 {
			toFind = append(toFind, tc.layers[0])
		}

		return assertDecisionJSONContains(t, err, toFind...)
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceOverlayMountPolicy_No_Matches failed: %v", err)
	}
}

// Verify that RegoSecurityPolicyEnforcer.EnforceOverlayMountPolicy doesn't
// return an error when there's a valid overlay target.
func Test_Rego_EnforceOverlayMountPolicy_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoOverlayTest(p, true)
		if err != nil {
			t.Error(err)
			return false
		}

		err = tc.policy.EnforceOverlayMountPolicy(
			p.ctx, tc.containerID, tc.layers, getOverlayMountTarget(tc.containerID))

		// getting an error means something is broken
		return err == nil
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceOverlayMountPolicy_Matches: %v", err)
	}
}

// Test that an image that contains layers that share a roothash value can be
// successfully mounted. This was a failure scenario in an earlier policy engine
// implementation.
func Test_Rego_EnforceOverlayMountPolicy_Layers_With_Same_Root_Hash(t *testing.T) {

	container := generateConstraintsContainer(testRand, 2, maxLayersInGeneratedContainer)

	// make the last two layers have the same hash value
	numLayers := len(container.Layers)
	container.Layers[numLayers-2] = container.Layers[numLayers-1]

	constraints := new(generatedConstraints)
	constraints.ctx = context.Background()
	constraints.containers = []*securityPolicyContainer{container}
	constraints.externalProcesses = generateExternalProcesses(testRand)
	securityPolicy := constraints.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatal("Unable to create security policy")
	}

	containerID := testDataGenerator.uniqueContainerID()

	layers, err := testDataGenerator.createValidOverlayForContainer(policy, container)
	if err != nil {
		t.Fatalf("error creating valid overlay: %v", err)
	}

	err = policy.EnforceOverlayMountPolicy(
		constraints.ctx, containerID, layers, getOverlayMountTarget(containerID))
	if err != nil {
		t.Fatalf("Unable to create an overlay where root hashes are the same")
	}
}

// Test that can we mount overlays across containers where some layers are
// shared and on the same device. A common example of this is a base image that
// is used by many containers.
// The setup for this test is rather complicated
func Test_Rego_EnforceOverlayMountPolicy_Layers_Shared_Layers(t *testing.T) {
	containerOne := generateConstraintsContainer(testRand, 1, 2)
	containerTwo := generateConstraintsContainer(testRand, 1, 10)

	sharedLayerIndex := 0

	// Make the two containers have the same base layer
	containerTwo.Layers[sharedLayerIndex] = containerOne.Layers[sharedLayerIndex]
	constraints := new(generatedConstraints)
	constraints.ctx = context.Background()
	constraints.containers = []*securityPolicyContainer{containerOne, containerTwo}
	constraints.externalProcesses = generateExternalProcesses(testRand)

	securityPolicy := constraints.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatal("Unable to create security policy")
	}

	//
	// Mount our first containers overlay. This should all work.
	//
	containerID := testDataGenerator.uniqueContainerID()

	// Create overlay
	containerOneOverlay := make([]string, len(containerOne.Layers))

	sharedMount := ""
	for i := 0; i < len(containerOne.Layers); i++ {
		mount := testDataGenerator.uniqueLayerMountTarget()
		err := policy.EnforceDeviceMountPolicy(constraints.ctx, mount, containerOne.Layers[i])
		if err != nil {
			t.Fatalf("Unexpected error mounting overlay device: %v", err)
		}
		if i == sharedLayerIndex {
			sharedMount = mount
		}

		containerOneOverlay[len(containerOneOverlay)-i-1] = mount
	}

	err = policy.EnforceOverlayMountPolicy(
		constraints.ctx, containerID, containerOneOverlay, getOverlayMountTarget(containerID))
	if err != nil {
		t.Fatalf("Unexpected error mounting overlay: %v", err)
	}

	//
	// Mount our second container overlay. This should all work.
	//
	containerID = testDataGenerator.uniqueContainerID()

	// Create overlay
	containerTwoOverlay := make([]string, len(containerTwo.Layers))

	for i := 0; i < len(containerTwo.Layers); i++ {
		var mount string
		if i != sharedLayerIndex {
			mount = testDataGenerator.uniqueLayerMountTarget()

			err := policy.EnforceDeviceMountPolicy(constraints.ctx, mount, containerTwo.Layers[i])
			if err != nil {
				t.Fatalf("Unexpected error mounting overlay device: %v", err)
			}
		} else {
			mount = sharedMount
		}

		containerTwoOverlay[len(containerTwoOverlay)-i-1] = mount
	}

	err = policy.EnforceOverlayMountPolicy(
		constraints.ctx, containerID, containerTwoOverlay, getOverlayMountTarget(containerID))
	if err != nil {
		t.Fatalf("Unexpected error mounting overlay: %v", err)
	}

	// A final sanity check that we really had a shared mount
	if containerOneOverlay[len(containerOneOverlay)-1] != containerTwoOverlay[len(containerTwoOverlay)-1] {
		t.Fatal("Ooops. Looks like we botched our test setup.")
	}
}

// Tests the specific case of trying to mount the same overlay twice using the
// same container id. This should be disallowed.
func Test_Rego_EnforceOverlayMountPolicy_Overlay_Single_Container_Twice(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoOverlayTest(p, true)
		if err != nil {
			t.Error(err)
			return false
		}

		overlayTarget := getOverlayMountTarget(tc.containerID)

		if err := tc.policy.EnforceOverlayMountPolicy(
			p.ctx, tc.containerID, tc.layers, overlayTarget); err != nil {
			t.Errorf("expected nil error got: %v", err)
			return false
		}

		if err := tc.policy.EnforceOverlayMountPolicy(
			p.ctx, tc.containerID, tc.layers, overlayTarget); err == nil {
			t.Errorf("able to create overlay for the same container twice")
			return false
		} else {
			return assertDecisionJSONContains(t, err, "overlay has already been mounted")
		}
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceOverlayMountPolicy_Overlay_Single_Container_Twice: %v", err)
	}
}

func Test_Rego_EnforceOverlayMountPolicy_Reusing_ID_Across_Overlays(t *testing.T) {
	constraints := new(generatedConstraints)
	constraints.ctx = context.Background()
	for i := 0; i < 2; i++ {
		constraints.containers = append(constraints.containers, generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer))
	}

	constraints.externalProcesses = generateExternalProcesses(testRand)

	securityPolicy := constraints.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	policy, err := newRegoPolicy(securityPolicy.marshalRego(),
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts), testOSType)
	if err != nil {
		t.Fatal(err)
	}

	containerID := testDataGenerator.uniqueContainerID()

	// First usage should work
	layerPaths, err := testDataGenerator.createValidOverlayForContainer(policy, constraints.containers[0])
	if err != nil {
		t.Fatalf("Unexpected error creating valid overlay: %v", err)
	}

	err = policy.EnforceOverlayMountPolicy(
		constraints.ctx, containerID, layerPaths, getOverlayMountTarget(containerID))
	if err != nil {
		t.Fatalf("Unexpected error mounting overlay filesystem: %v", err)
	}

	// Reusing container ID with another overlay should fail
	layerPaths, err = testDataGenerator.createValidOverlayForContainer(policy, constraints.containers[1])
	if err != nil {
		t.Fatalf("Unexpected error creating valid overlay: %v", err)
	}

	err = policy.EnforceOverlayMountPolicy(
		constraints.ctx, containerID, layerPaths, getOverlayMountTarget(containerID))
	if err == nil {
		t.Fatalf("Unexpected success mounting overlay filesystem")
	}
}

// work directly on the internal containers
// Test that if more than 1 instance of the same image is started, that we can
// create all the overlays that are required. So for example, if there are
// 13 instances of image X that all share the same overlay of root hashes,
// all 13 should be allowed.
func Test_Rego_EnforceOverlayMountPolicy_Multiple_Instances_Same_Container(t *testing.T) {
	for containersToCreate := 13; containersToCreate <= maxContainersInGeneratedConstraints; containersToCreate++ {
		constraints := new(generatedConstraints)
		constraints.ctx = context.Background()
		constraints.externalProcesses = generateExternalProcesses(testRand)

		for i := 1; i <= containersToCreate; i++ {
			arg := "command " + strconv.Itoa(i)
			c := &securityPolicyContainer{
				Command: []string{arg},
				Layers:  []string{"1", "2"},
			}

			constraints.containers = append(constraints.containers, c)
		}

		securityPolicy := constraints.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

		if err != nil {
			t.Fatalf("failed create enforcer")
		}

		for i := 0; i < len(constraints.containers); i++ {
			layerPaths, err := testDataGenerator.createValidOverlayForContainer(policy, constraints.containers[i])
			if err != nil {
				t.Fatal("unexpected error on test setup")
			}

			id := testDataGenerator.uniqueContainerID()
			err = policy.EnforceOverlayMountPolicy(
				constraints.ctx, id, layerPaths, getOverlayMountTarget(id))
			if err != nil {
				t.Fatalf("failed with %d containers", containersToCreate)
			}
		}
	}
}

func Test_Rego_EnforceOverlayMountPolicy_MountFail(t *testing.T) {
	f := func(gc *generatedConstraints, commitOnEnforcementFailure bool) bool {
		securityPolicy := gc.toPolicy()
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}
		tc := selectContainerFromContainerList(gc.containers, testRand)
		tid := testDataGenerator.uniqueContainerID()
		scratchTarget := getScratchDiskMountTarget(tid)

		errSimulatedFailure := errors.New("simulated failure")

		err = policy.WithMetadataRollback(func() error {
			return policy.EnforceRWDeviceMountPolicy(gc.ctx, scratchTarget, true, true, "xfs")
		})
		if err != nil {
			t.Errorf("failed to EnforceRWDeviceMountPolicy: %v", err)
			return false
		}

		layerToErr := testRand.Intn(len(tc.Layers))
		errLayerPathIndex := len(tc.Layers) - layerToErr - 1
		layerPaths := make([]string, len(tc.Layers))
		for i, layerHash := range tc.Layers {
			target := testDataGenerator.uniqueLayerMountTarget()
			layerPaths[len(tc.Layers)-i-1] = target
			var policyErr error
			err = policy.WithMetadataRollback(func() error {
				policyErr = policy.EnforceDeviceMountPolicy(gc.ctx, target, layerHash)
				if policyErr != nil {
					return policyErr
				}
				if i == layerToErr {
					// Simulate a mount failure at this point, which will cause us to rollback.
					return errSimulatedFailure
				}
				return nil
			})
			if policyErr != nil {
				t.Errorf("failed to EnforceDeviceMountPolicy: %v", policyErr)
				return false
			}
		}

		overlayTarget := getOverlayMountTarget(tid)
		var policyErr error
		err = policy.WithMetadataRollback(func() error {
			policyErr = policy.EnforceOverlayMountPolicy(gc.ctx, tid, layerPaths, overlayTarget)
			if commitOnEnforcementFailure {
				return nil
			}
			return policyErr
		})
		if err != nil && commitOnEnforcementFailure {
			t.Errorf("Expected WithMetadataRollback to not return an error, but got: %v", err)
			return false
		}
		if !assertDecisionJSONContains(t, policyErr, append(slices.Clone(layerPaths), "no matching containers for overlay")...) {
			return false
		}

		layerPathsWithoutErr := make([]string, 0)
		for i, layerPath := range layerPaths {
			if i != errLayerPathIndex {
				layerPathsWithoutErr = append(layerPathsWithoutErr, layerPath)
			}
		}

		err = policy.WithMetadataRollback(func() error {
			policyErr = policy.EnforceOverlayMountPolicy(gc.ctx, tid, layerPathsWithoutErr, overlayTarget)
			if commitOnEnforcementFailure {
				return nil
			}
			return policyErr
		})
		if err != nil && commitOnEnforcementFailure {
			t.Errorf("Expected WithMetadataRollback to not return an error, but got: %v", err)
			return false
		}
		if !assertDecisionJSONContains(t, policyErr, append(slices.Clone(layerPathsWithoutErr), "no matching containers for overlay")...) {
			return false
		}

		retryTarget := layerPaths[errLayerPathIndex]
		err = policy.WithMetadataRollback(func() error {
			return policy.EnforceDeviceMountPolicy(gc.ctx, retryTarget, tc.Layers[layerToErr])
		})
		if err != nil {
			t.Errorf("failed to EnforceDeviceMountPolicy again after one previous reverted failure: %v", err)
			return false
		}
		err = policy.EnforceOverlayMountPolicy(gc.ctx, tid, layerPaths, overlayTarget)
		if err != nil {
			t.Errorf("failed to EnforceOverlayMountPolicy after one previous reverted failure: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceOverlayMountPolicy_MountFail: %v", err)
	}
}

func Test_Rego_EnforceOverlayUnmountPolicy(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoOverlayTest(p, true)
		if err != nil {
			t.Error(err)
			return false
		}

		target := getOverlayMountTarget(tc.containerID)
		err = tc.policy.EnforceOverlayMountPolicy(p.ctx, tc.containerID, tc.layers, target)
		if err != nil {
			t.Errorf("Failure setting up overlay for testing: %v", err)
			return false
		}

		err = tc.policy.EnforceOverlayUnmountPolicy(p.ctx, target)
		if err != nil {
			t.Errorf("Unexpected policy enforcement failure: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceOverlayUnmountPolicy: %v", err)
	}
}

func Test_Rego_EnforceOverlayUnmountPolicy_No_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoOverlayTest(p, true)
		if err != nil {
			t.Error(err)
			return false
		}

		target := getOverlayMountTarget(tc.containerID)
		err = tc.policy.EnforceOverlayMountPolicy(p.ctx, tc.containerID, tc.layers, target)
		if err != nil {
			t.Errorf("Failure setting up overlay for testing: %v", err)
			return false
		}

		badTarget := getOverlayMountTarget(generateContainerID(testRand))
		err = tc.policy.EnforceOverlayUnmountPolicy(p.ctx, badTarget)
		if err == nil {
			t.Errorf("Unexpected policy enforcement success: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceOverlayUnmountPolicy: %v", err)
	}
}

func Test_Rego_EnforceCommandPolicy_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, generateCommand(testRand), tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid command")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_EnforceCommandPolicy_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_ConstrainedStrategies(t *testing.T) {
	// Exercise both policy OS types without requiring a Windows test runner.
	for _, osType := range []string{"linux", "windows"} {
		t.Run(osType, func(t *testing.T) {
			testRegoConstrainedEnvRules(t, osType)
		})
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_Re2Match(t *testing.T) {
	testFunc := func(gc *generatedConstraints) bool {
		container := selectContainerFromContainerList(gc.containers, testRand)
		// add a rule to re2 match
		re2MatchRule := EnvRuleConfig{
			Strategy: EnvVarRuleRegex,
			Rule:     "PREFIX_.+=.+",
		}

		// it must pass even if there is leading ^ and trailing $ in the rule
		re2MatchPrefix := EnvRuleConfig{
			Strategy: EnvVarRuleRegex,
			Rule:     "^LEAD_.+=.+_TRAIL$",
		}

		container.EnvRules = append(container.EnvRules, re2MatchRule, re2MatchPrefix)

		tc, err := setupRegoCreateContainerTest(gc, container, false)
		if err != nil {
			t.Error(err)
			return false
		}

		envList := append(tc.envList, "PREFIX_FOO=BAR", "LEAD_FOO=BAR_TRAIL")
		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// getting an error means something is broken
		if err != nil {
			t.Errorf("Expected container setup to be allowed. It wasn't: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceEnvironmentVariablePolicy_Re2Match: %v", err)
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_Re2MisMatch(t *testing.T) {
	testFunc := func(gc *generatedConstraints) bool {
		container := selectContainerFromContainerList(gc.containers, testRand)
		// add a rule to re2 match
		re2MatchRule := EnvRuleConfig{
			Strategy: EnvVarRuleRegex,
			Rule:     "PREFIX_.+=.+BAR$",
		}

		container.EnvRules = append(container.EnvRules, re2MatchRule)

		tc, err := setupRegoCreateContainerTest(gc, container, false)
		if err != nil {
			t.Error(err)
			return false
		}

		envList := append(tc.envList, "PREFIX_FOO=BAR_FOO")
		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid env list", "PREFIX_FOO")
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceEnvironmentVariablePolicy_Re2Match: %v", err)
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_NotAllMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		// Generate a new random env var that will not be in the allowed list
		envList := append(tc.envList, generateRandomEnvironmentVariable(testRand))
		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		problematicKey := strings.Split(envList[len(envList)-1], "=")[0]
		return assertDecisionJSONContains(t, err, "invalid env list", problematicKey)
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceEnvironmentVariablePolicy_NotAllMatches: %v", err)
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_RegexPatterns(t *testing.T) {
	testCases := []struct {
		rule             string
		expectMatches    []string
		expectNotMatches []string
		skipAddAnchors   bool
	}{
		{
			rule:             "PREFIX_.+=.+",
			expectMatches:    []string{"PREFIX_FOO=BAR"},
			expectNotMatches: []string{"PREFIX_FOO=", "SOMETHING=ELSE", "SOMETHING_PREFIX_FOO=BAR"},
		},
		{
			rule:             "PREFIX_.+=.+BAR",
			expectMatches:    []string{"PREFIX_FOO=FOO_BAR"},
			expectNotMatches: []string{"PREFIX_FOO=BAR_FOO"},
		},
		{
			rule:             "SIMPLE_VAR=.+",
			expectMatches:    []string{"SIMPLE_VAR=FOO"},
			expectNotMatches: []string{"SIMPLE_VAR=", "SOMETHING=ELSE", "SOMETHING=ELSE:SIMPLE_VAR=FOO", "SIMPLE_VAR_FOO=BAR", "SIMPLE_VAR"},
		},
		{
			rule:             "SIMPLE_VAR=.*",
			expectMatches:    []string{"SIMPLE_VAR=FOO", "SIMPLE_VAR="},
			expectNotMatches: []string{"SIMPLE_VAR"},
		},
		{
			rule:             "SIMPLE_VAR=",
			expectMatches:    []string{"SIMPLE_VAR="},
			expectNotMatches: []string{"SIMPLE_VAR", "SIMPLE_VAR=FOO"},
		},
		{
			rule:             "",
			expectMatches:    []string{},
			expectNotMatches: []string{"ANYTHING", "ANYTHING=ELSE"},
		},
		{
			rule:             "(^PREFIX1|^PREFIX2)=.+$",
			expectMatches:    []string{"PREFIX1=FOO", "PREFIX2=BAR"},
			expectNotMatches: []string{"PREFIX3_FOO=BAR", "PREFIX1=", "SOMETHING=ELSE", ""},
			skipAddAnchors:   true,
		},
	}

	testRule := func(rule string, expectMatches, expectNotMatches []string) {
		testName := rule
		if testName == "" {
			testName = "(empty)"
		}
		t.Run(testName, func(t *testing.T) {
			gc := generateConstraints(testRand, 1)
			container := selectContainerFromContainerList(gc.containers, testRand)
			container.EnvRules = append(container.EnvRules, EnvRuleConfig{
				Strategy: EnvVarRuleRegex,
				Rule:     rule,
			})
			gc.allowEnvironmentVariableDropping = false

			for _, env := range expectMatches {
				tc, err := setupRegoCreateContainerTest(gc, container, false)
				if err != nil {
					t.Error(err)
					return
				}

				tc.envList = append(tc.envList, env)
				envsToKeep, _, _, err := tc.policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

				// getting an error means something is broken
				if err != nil {
					t.Errorf("Expected container creation to be allowed for env %s. It wasn't: %v", env, err)
					return
				}

				if !areStringArraysEqual(envsToKeep, tc.envList) {
					t.Errorf("Expected env %s to be kept, but it was not in the returned envs: %v", env, envsToKeep)
					return
				}
			}

			for _, env := range expectNotMatches {
				tc, err := setupRegoCreateContainerTest(gc, container, false)
				if err != nil {
					t.Error(err)
					return
				}

				tc.envList = append(tc.envList, env)
				_, _, _, err = tc.policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

				// not getting an error means something is broken
				if err == nil {
					t.Errorf("Expected container creation not to be allowed for env %s. It was allowed: %v", env, err)
					return
				}

				envName := strings.Split(env, "=")[0]
				assertDecisionJSONContains(t, err, "invalid env list", envName)
			}
		})
	}

	for _, testCase := range testCases {
		if !testCase.skipAddAnchors {
			for _, rule := range []string{
				testCase.rule,
				"^" + testCase.rule,
				testCase.rule + "$",
				"^" + testCase.rule + "$",
			} {
				testRule(rule, testCase.expectMatches, testCase.expectNotMatches)
			}
		} else {
			testRule(testCase.rule, testCase.expectMatches, testCase.expectNotMatches)
		}
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_DropEnvs(t *testing.T) {
	testFunc := func(gc *generatedConstraints) bool {
		gc.allowEnvironmentVariableDropping = true
		container := selectContainerFromContainerList(gc.containers, testRand)

		tc, err := setupRegoCreateContainerTest(gc, container, false)
		if err != nil {
			t.Error(err)
			return false
		}

		extraRules := generateEnvironmentVariableRules(testRand)
		extraEnvs := buildEnvironmentVariablesFromEnvRules(extraRules, testRand)

		envList := append(tc.envList, extraEnvs...)
		actual, _, _, err := tc.policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// getting an error means something is broken
		if err != nil {
			t.Errorf("Expected container creation to be allowed. It wasn't: %v", err)
			return false
		}

		if !areStringArraysEqual(actual, tc.envList) {
			t.Errorf("environment variables were not dropped correctly.")
			return false
		}

		return true
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceEnvironmentVariablePolicy_DropEnvs: %v", err)
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_DropEnvs_Multiple(t *testing.T) {
	tc, err := setupRegoDropEnvsTest(false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	extraRules := generateEnvironmentVariableRules(testRand)
	extraEnvs := buildEnvironmentVariablesFromEnvRules(extraRules, testRand)

	envList := append(tc.envList, extraEnvs...)
	actual, _, _, err := tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	// getting an error means something is broken
	if err != nil {
		t.Errorf("Expected container creation to be allowed. It wasn't: %v", err)
	}

	if !areStringArraysEqual(actual, tc.envList) {
		t.Error("environment variables were not dropped correctly.")
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_DropEnvs_Multiple_NoMatch(t *testing.T) {
	tc, err := setupRegoDropEnvsTest(true)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	extraRules := generateEnvironmentVariableRules(testRand)
	extraEnvs := buildEnvironmentVariablesFromEnvRules(extraRules, testRand)

	envList := append(tc.envList, extraEnvs...)
	actual, _, _, err := tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	// not getting an error means something is broken
	if err == nil {
		t.Error("expected container creation not to be allowed.")
	}

	if actual != nil {
		t.Error("envList should be nil")
	}
}

func Test_Rego_WorkingDirectoryPolicy_NoMatches(t *testing.T) {
	testFunc := func(gc *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(gc)
		if err != nil {
			t.Error(err)
			return false
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, randString(testRand, 20), tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid working directory")
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_WorkingDirectoryPolicy_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}
		//t.Logf("Policy: %s", tc.policy.base64policy)
		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// getting an error means something is broken
		if err != nil {
			t.Error(err)
			return false
		}
		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Start_All_Containers(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		securityPolicy := p.toPolicy()
		defaultMounts := generateMounts(testRand)
		privilegedMounts := generateMounts(testRand)

		policy, err := newRegoPolicy(securityPolicy.marshalRego(),
			toOCIMounts(defaultMounts),
			toOCIMounts(privilegedMounts), testOSType)
		if err != nil {
			t.Error(err)
			return false
		}

		for _, container := range p.containers {
			containerID, err := mountImageForContainer(policy, container)
			if err != nil {
				t.Error(err)
				return false
			}

			envList := buildEnvironmentVariablesFromEnvRules(container.EnvRules, testRand)
			user := buildIDNameFromConfig(container.User.UserIDName, testRand)
			groups := buildGroupIDNamesFromUser(container.User, testRand)

			sandboxID := testDataGenerator.uniqueSandboxID()
			mounts := container.Mounts
			mounts = append(mounts, defaultMounts...)
			if container.AllowElevated {
				mounts = append(mounts, privilegedMounts...)
			}
			mountSpec := buildMountSpecFromMountArray(mounts, sandboxID, testRand)
			capabilities := container.Capabilities.toExternal()
			seccomp := container.SeccompProfileSHA256

			_, _, _, err = policy.EnforceCreateContainerPolicy(p.ctx, sandboxID, containerID, container.Command, envList, container.WorkingDir, mountSpec.Mounts, false, container.NoNewPrivileges, user, groups, container.User.Umask, &capabilities, seccomp)

			// getting an error means something is broken
			if err != nil {
				t.Error(err)
				return false
			}
		}

		return true

	}

	if err := quick.Check(f, &quick.Config{MaxCount: 10, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Start_All_Containers: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Invalid_ContainerID(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		containerID := testDataGenerator.uniqueContainerID()
		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		return err != nil
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Invalid_ContainerID: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Same_Container_Twice(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
		if err != nil {
			t.Error("Unable to start valid container.")
			return false
		}
		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
		if err == nil {
			t.Error("Able to start a container with already used id.")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Same_Container_Twice: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		capabilities := tc.capabilities
		capabilities.Bounding = alterCapabilitySet(testRand, capabilities.Bounding)
		capabilities.Effective = alterCapabilitySet(testRand, capabilities.Effective)
		capabilities.Inheritable = alterCapabilitySet(testRand, capabilities.Inheritable)
		capabilities.Permitted = alterCapabilitySet(testRand, capabilities.Permitted)
		capabilities.Ambient = alterCapabilitySet(testRand, capabilities.Ambient)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, capabilities, tc.seccomp)

		if err == nil {
			t.Error("Unexpected success with incorrect capabilities")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Capabilities_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_SubsetDoesntMatch(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		if len(tc.capabilities.Bounding) > 0 {
			capabilities := copyLinuxCapabilities(*tc.capabilities)
			capabilities.Bounding = subsetCapabilitySet(testRand, copyStrings(capabilities.Bounding))

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

			if err == nil {
				t.Error("Unexpected success with bounding as a subset of allowed capabilities")
				return false
			}
		}

		if len(tc.capabilities.Effective) > 0 {
			capabilities := copyLinuxCapabilities(*tc.capabilities)
			capabilities.Effective = subsetCapabilitySet(testRand, copyStrings(capabilities.Effective))

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

			if err == nil {
				t.Error("Unexpected success with effective as a subset of allowed capabilities")
				return false
			}
		}

		if len(tc.capabilities.Inheritable) > 0 {
			capabilities := copyLinuxCapabilities(*tc.capabilities)
			capabilities.Inheritable = subsetCapabilitySet(testRand, copyStrings(capabilities.Inheritable))

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

			if err == nil {
				t.Error("Unexpected success with inheritable as a subset of allowed capabilities")
				return false
			}
		}

		if len(tc.capabilities.Permitted) > 0 {
			capabilities := copyLinuxCapabilities(*tc.capabilities)
			capabilities.Permitted = subsetCapabilitySet(testRand, copyStrings(capabilities.Permitted))

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

			if err == nil {
				t.Error("Unexpected success with permitted as a subset of allowed capabilities")
				return false
			}
		}

		if len(tc.capabilities.Ambient) > 0 {
			capabilities := copyLinuxCapabilities(*tc.capabilities)
			capabilities.Ambient = subsetCapabilitySet(testRand, copyStrings(capabilities.Ambient))

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

			if err == nil {
				t.Error("Unexpected success with ambient as a subset of allowed capabilities")
				return false
			}
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Capabilities_SubsetDoesntMatch: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_SupersetDoesntMatch(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		capabilities := copyLinuxCapabilities(*tc.capabilities)
		capabilities.Bounding = superCapabilitySet(testRand, copyStrings(capabilities.Bounding))

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

		if err == nil {
			t.Error("Unexpected success with bounding as a superset of allowed capabilities")
			return false
		}

		capabilities = copyLinuxCapabilities(*tc.capabilities)
		capabilities.Effective = superCapabilitySet(testRand, copyStrings(capabilities.Effective))

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

		if err == nil {
			t.Error("Unexpected success with effective as a superset of allowed capabilities")
			return false
		}

		capabilities = copyLinuxCapabilities(*tc.capabilities)
		capabilities.Inheritable = superCapabilitySet(testRand, copyStrings(capabilities.Inheritable))

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

		if err == nil {
			t.Error("Unexpected success with inheritable as a superset of allowed capabilities")
			return false
		}

		capabilities = copyLinuxCapabilities(*tc.capabilities)
		capabilities.Permitted = superCapabilitySet(testRand, copyStrings(capabilities.Permitted))

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

		if err == nil {
			t.Error("Unexpected success with permitted as a superset of allowed capabilities")
			return false
		}

		capabilities = copyLinuxCapabilities(*tc.capabilities)
		capabilities.Ambient = superCapabilitySet(testRand, copyStrings(capabilities.Ambient))

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

		if err == nil {
			t.Error("Unexpected success with ambient as a superset of allowed capabilities")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Capabilities_SupersetDoesntMatch: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_DenialHasErrorMessage(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	tc, err := setupSimpleRegoCreateContainerTest(constraints)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := tc.capabilities
	capabilities.Bounding = alterCapabilitySet(testRand, capabilities.Bounding)
	capabilities.Effective = alterCapabilitySet(testRand, capabilities.Effective)
	capabilities.Inheritable = alterCapabilitySet(testRand, capabilities.Inheritable)
	capabilities.Permitted = alterCapabilitySet(testRand, capabilities.Permitted)
	capabilities.Ambient = alterCapabilitySet(testRand, capabilities.Ambient)

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, capabilities, tc.seccomp)

	if err == nil {
		t.Error("Unexpected success with incorrect capabilities")
	}

	if !assertDecisionJSONContains(t, err, "capabilities don't match") {
		t.Fatal("No error message given for denial by capability mismatch")
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_UndecidableHasErrorMessage(t *testing.T) {
	constraints := generateConstraints(testRand, 1)

	// Capabilities setup needed to trigger error
	testCaps := []string{"one", "two", "three"}
	firstCaps := []string{"one", "three"}
	secondCaps := []string{"two", "three"}

	incomingCapabilities := &oci.LinuxCapabilities{
		Bounding:    testCaps,
		Effective:   testCaps,
		Inheritable: testCaps,
		Permitted:   testCaps,
		Ambient:     testCaps,
	}

	firstContainerCapabilities := &capabilitiesInternal{
		Bounding:    firstCaps,
		Effective:   firstCaps,
		Inheritable: firstCaps,
		Permitted:   firstCaps,
		Ambient:     firstCaps,
	}

	secondContainerCapabilities := &capabilitiesInternal{
		Bounding:    secondCaps,
		Effective:   secondCaps,
		Inheritable: secondCaps,
		Permitted:   secondCaps,
		Ambient:     secondCaps,
	}

	// setup container one
	constraints.containers[0].Capabilities = firstContainerCapabilities

	// Add a second container that is the same as first container except it
	// differs for "initial create" values only in terms of capabilities
	duplicate := &securityPolicyContainer{
		Command:              constraints.containers[0].Command,
		EnvRules:             constraints.containers[0].EnvRules,
		WorkingDir:           constraints.containers[0].WorkingDir,
		Mounts:               constraints.containers[0].Mounts,
		Layers:               constraints.containers[0].Layers,
		AllowElevated:        constraints.containers[0].AllowElevated,
		AllowStdioAccess:     constraints.containers[0].AllowStdioAccess,
		NoNewPrivileges:      constraints.containers[0].NoNewPrivileges,
		User:                 constraints.containers[0].User,
		SeccompProfileSHA256: constraints.containers[0].SeccompProfileSHA256,
		// Difference here is our test case
		Capabilities: secondContainerCapabilities,
		// Don't care. Can be different
		ExecProcesses: generateExecProcesses(testRand),
		Signals:       generateListOfSignals(testRand, 0, maxSignalNumber),
	}

	constraints.containers = append(constraints.containers, duplicate)

	// Undecidable is only possible for create container if dropping is on
	constraints.allowCapabilityDropping = true

	tc, err := setupSimpleRegoCreateContainerTest(constraints)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, incomingCapabilities, tc.seccomp)

	if err == nil {
		t.Fatal("Unexpected success with undecidable capabilities")
	}

	if !assertDecisionJSONContains(t, err, "containers only distinguishable by capabilties") {
		t.Fatal("No error message given for undecidable based on capabilities mismatch")
	}
}

func Test_Rego_EnforceCreateContainer_CapabilitiesIsNil(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	tc, err := setupSimpleRegoCreateContainerTest(constraints)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, nil, tc.seccomp)

	if err == nil {
		t.Fatal("Unexpected success with nil capabilities")
	}

	if err.Error() != capabilitiesNilError {
		t.Fatal("No error message given for denial by capability being nil")
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_Null_Elevated(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].AllowElevated = true
	constraints.containers[0].Capabilities = nil
	tc, err := setupSimpleRegoCreateContainerTest(constraints)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := capabilitiesInternal{
		Bounding:    DefaultUnprivilegedCapabilities(),
		Effective:   DefaultUnprivilegedCapabilities(),
		Inheritable: []string{},
		Permitted:   DefaultUnprivilegedCapabilities(),
		Ambient:     []string{},
	}.toExternal()

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

	if err != nil {
		t.Fatal("Unexpected failure with null capabilities and elevated: %w", err)
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_Null(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].AllowElevated = false
	constraints.containers[0].Capabilities = nil
	tc, err := setupSimpleRegoCreateContainerTest(constraints)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := capabilitiesInternal{
		Bounding:    DefaultUnprivilegedCapabilities(),
		Effective:   DefaultUnprivilegedCapabilities(),
		Inheritable: []string{},
		Permitted:   DefaultUnprivilegedCapabilities(),
		Ambient:     []string{},
	}.toExternal()

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

	if err != nil {
		t.Fatal("Unexpected failure with null capabilities: %w", err)
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_Null_Elevated_Privileged(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].AllowElevated = true
	constraints.containers[0].Capabilities = nil
	tc, err := setupSimpleRegoCreateContainerTest(constraints)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := capabilitiesInternal{
		Bounding:    DefaultPrivilegedCapabilities(),
		Effective:   DefaultPrivilegedCapabilities(),
		Inheritable: DefaultPrivilegedCapabilities(),
		Permitted:   DefaultPrivilegedCapabilities(),
		Ambient:     []string{},
	}.toExternal()

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, true, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

	if err != nil {
		t.Fatal("Unexpected failure with null capabilities when elevated and privileged: %w", err)
	}
}

func Test_Rego_EnforceExecInContainer_Capabilities_Null_Elevated(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].AllowElevated = true
	constraints.containers[0].Capabilities = nil
	tc, err := setupRegoRunningContainerTest(constraints, false)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := capabilitiesInternal{
		Bounding:    DefaultUnprivilegedCapabilities(),
		Effective:   DefaultUnprivilegedCapabilities(),
		Inheritable: []string{},
		Permitted:   DefaultUnprivilegedCapabilities(),
		Ambient:     []string{},
	}.toExternal()

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)

	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(constraints.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

	if err != nil {
		t.Fatal("Unexpected failure with null capabilities and elevated: %w", err)
	}
}

func Test_Rego_EnforceExecInContainer_Capabilities_Null(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].Capabilities = nil
	tc, err := setupRegoRunningContainerTest(constraints, false)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := capabilitiesInternal{
		Bounding:    DefaultUnprivilegedCapabilities(),
		Effective:   DefaultUnprivilegedCapabilities(),
		Inheritable: []string{},
		Permitted:   DefaultUnprivilegedCapabilities(),
		Ambient:     []string{},
	}.toExternal()

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)

	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(constraints.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

	if err != nil {
		t.Fatal("Unexpected failure with null capabilities: %w", err)
	}
}

func Test_Rego_EnforceExecInContainer_Capabilities_Null_Elevated_Privileged(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].AllowElevated = true
	constraints.containers[0].Capabilities = nil
	tc, err := setupRegoRunningContainerTest(constraints, true)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := capabilitiesInternal{
		Bounding:    DefaultPrivilegedCapabilities(),
		Effective:   DefaultPrivilegedCapabilities(),
		Inheritable: DefaultPrivilegedCapabilities(),
		Permitted:   DefaultPrivilegedCapabilities(),
		Ambient:     []string{},
	}.toExternal()

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)

	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(constraints.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

	if err != nil {
		t.Fatal("Unexpected failure with null capabilities when elevated and privileged: %w", err)
	}
}

func Test_Rego_EnforceCreateContainer_CapabilitiesAreEmpty(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].Capabilities.Bounding = make([]string, 0)
	constraints.containers[0].Capabilities.Effective = make([]string, 0)
	constraints.containers[0].Capabilities.Inheritable = make([]string, 0)
	constraints.containers[0].Capabilities.Permitted = make([]string, 0)
	constraints.containers[0].Capabilities.Ambient = make([]string, 0)

	tc, err := setupSimpleRegoCreateContainerTest(constraints)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := oci.LinuxCapabilities{}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

	if err != nil {
		t.Fatal("Unexpected failure")
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_Drop(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		p.allowCapabilityDropping = true
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		capabilities := copyLinuxCapabilities(*tc.capabilities)
		extraCapabilities := generateCapabilities(testRand)
		capabilities.Bounding = append(capabilities.Bounding, extraCapabilities.Bounding...)
		capabilities.Effective = append(capabilities.Effective, extraCapabilities.Effective...)
		capabilities.Inheritable = append(capabilities.Inheritable, extraCapabilities.Inheritable...)
		capabilities.Permitted = append(capabilities.Permitted, extraCapabilities.Permitted...)
		capabilities.Ambient = append(capabilities.Ambient, extraCapabilities.Ambient...)

		_, actual, _, err := tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, &capabilities, tc.seccomp)

		if err != nil {
			t.Errorf("Expected container creation to be allowed. It wasn't for extra capabilities: %v", err)
			return false
		}

		if !areStringArraysEqual(actual.Bounding, tc.capabilities.Bounding) {
			t.Errorf("bounding capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Effective, tc.capabilities.Effective) {
			t.Errorf("effective capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Inheritable, tc.capabilities.Inheritable) {
			t.Errorf("inheritable capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Permitted, tc.capabilities.Permitted) {
			t.Errorf("permitted capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Ambient, tc.capabilities.Ambient) {
			t.Errorf("ambient capabilities were not dropped correctly.")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Capabilities_Drop: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_Capabilities_Drop_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		p.allowCapabilityDropping = true
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		capabilities := generateCapabilities(testRand)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, capabilities, tc.seccomp)

		if err == nil {
			t.Errorf("Unexpected success with non matching capabilities set and dropping")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_Capabilities_Drop_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_RequireNoDevices(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		privileged := false

		_, _, _, err = tc.policy.EnforceCreateContainerPolicyV2(p.ctx, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, tc.user, &CreateContainerOptions{
			SandboxID:            tc.sandboxID,
			Privileged:           &privileged,
			NoNewPrivileges:      &tc.noNewPrivileges,
			Groups:               tc.groups,
			Umask:                tc.umask,
			Capabilities:         tc.capabilities,
			SeccompProfileSHA256: tc.seccomp,
			LinuxDevices: []oci.LinuxDevice{
				{
					Path: "/test",
				},
			},
		})

		return assertDecisionJSONContains(t, err, "devices not supported")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainer_RequireNoDevices: %v", err)
	}
}

func Test_Rego_ExtendDefaultMounts(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		defaultMounts := generateMounts(testRand)
		_ = tc.policy.ExtendDefaultMounts(toOCIMounts(defaultMounts))

		additionalMounts := buildMountSpecFromMountArray(defaultMounts, tc.sandboxID, testRand)
		tc.mounts = append(tc.mounts, additionalMounts.Mounts...)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		if err != nil {
			t.Error(err)
			return false
		} else {
			return true
		}
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExtendDefaultMounts: %v", err)
	}
}

func Test_Rego_MountPolicy_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		invalidMounts := generateMounts(testRand)
		additionalMounts := buildMountSpecFromMountArray(invalidMounts, tc.sandboxID, testRand)
		tc.mounts = append(tc.mounts, additionalMounts.Mounts...)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			t.Error("We added additional mounts not in policyS and it didn't result in an error")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid mount list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MountPolicy_NoMatches: %v", err)
	}
}

func Test_Rego_MountPolicy_NotAllOptionsFromConstraints(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		inputMounts := tc.mounts
		mindex := randMinMax(testRand, 0, int32(len(tc.mounts)-1))
		options := inputMounts[mindex].Options
		inputMounts[mindex].Options = options[:len(options)-1]

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid mount list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MountPolicy_NotAllOptionsFromConstraints: %v", err)
	}
}

func Test_Rego_MountPolicy_BadSource(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		index := randMinMax(testRand, 0, int32(len(tc.mounts)-1))
		tc.mounts[index].Source = randString(testRand, maxGeneratedMountSourceLength)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid mount list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MountPolicy_BadSource: %v", err)
	}
}

func Test_Rego_MountPolicy_BadDestination(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		index := randMinMax(testRand, 0, int32(len(tc.mounts)-1))
		tc.mounts[index].Destination = randString(testRand, maxGeneratedMountDestinationLength)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid mount list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MountPolicy_BadDestination: %v", err)
	}
}

func Test_Rego_MountPolicy_BadType(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		index := randMinMax(testRand, 0, int32(len(tc.mounts)-1))
		tc.mounts[index].Type = randString(testRand, 4)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid mount list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MountPolicy_BadType: %v", err)
	}
}

func Test_Rego_MountPolicy_BadOption(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		mindex := randMinMax(testRand, 0, int32(len(tc.mounts)-1))
		mountToChange := tc.mounts[mindex]
		oindex := randMinMax(testRand, 0, int32(len(mountToChange.Options)-1))
		tc.mounts[mindex].Options[oindex] = randString(testRand, maxGeneratedMountOptionLength)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			t.Error("We changed a mount option and it didn't result in an error")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid mount list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MountPolicy_BadOption: %v", err)
	}
}

func Test_Rego_MountPolicy_MountPrivilegedWhenNotAllowed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoPrivilegedMountTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		mindex := randMinMax(testRand, 0, int32(len(tc.mounts)-1))
		mountToChange := tc.mounts[mindex]
		oindex := randMinMax(testRand, 0, int32(len(mountToChange.Options)-1))
		tc.mounts[mindex].Options[oindex] = randString(testRand, maxGeneratedMountOptionLength)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			t.Error("We tried to mount a privileged mount when not allowed and it didn't result in an error")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid mount list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MountPolicy_BadOption: %v", err)
	}
}

// Tests whether an error is raised if support information is requested for
// an enforcement point which does not have stored version information.
func Test_Rego_Version_Unregistered_Enforcement_Point(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	securityPolicy := gc.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create a new Rego policy: %v", err)
	}

	enforcementPoint := testDataGenerator.uniqueEnforcementPoint()
	_, err = policy.queryEnforcementPoint(enforcementPoint)

	// we expect an error, not getting one means something is broken
	if err == nil {
		t.Fatal("an error was not thrown when asking whether an unregistered enforcement point was available")
	}
}

// Tests whether an error is raised if support information is requested for
// a version of an enforcement point which is of a later version than the
// framework. This should not happen, but may occur during development if
// version numbers have been entered incorrectly.
func Test_Rego_Version_Future_Enforcement_Point(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	securityPolicy := gc.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create a new Rego policy: %v", err)
	}

	err = policy.injectTestAPI()
	if err != nil {
		t.Fatal(err)
	}

	_, err = policy.queryEnforcementPoint("__fixture_for_future_test__")

	// we expect an error, not getting one means something is broken
	if err == nil {
		t.Fatalf("an error was not thrown when asking whether an enforcement point from the future was available")
	}

	expected_error := "enforcement point rule __fixture_for_future_test__ is invalid"
	if err.Error() != expected_error {
		t.Fatalf("error message when asking for a future enforcement point was incorrect.")
	}
}

func Test_Rego_Unsupported_APIVersion(t *testing.T) {
	tests := []struct {
		name       string
		versionKey string
		version    string
		supported  bool
	}{
		{
			name:       "below minimum",
			versionKey: "api_version",
			version:    "0.5.9",
		},
		{
			name:       "minimum",
			versionKey: "api_version",
			version:    "0.6.0",
			supported:  true,
		},
		{
			name:       "above minimum",
			versionKey: "api_version",
			version:    "0.7.0",
			supported:  true,
		},
		{
			name:       "deprecated key below minimum",
			versionKey: "api_svn",
			version:    "0.5.9",
		},
		{
			name:       "deprecated key at minimum",
			versionKey: "api_svn",
			version:    "0.6.0",
			supported:  true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			code := fmt.Sprintf("package policy\n\n%s := %q", test.versionKey, test.version)
			_, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)
			if test.supported {
				if err != nil {
					t.Fatalf("supported policy version %s was rejected: %v", test.version, err)
				}
				return
			}

			if err == nil {
				t.Fatalf("unsupported policy version %s was accepted", test.version)
			}
		})
	}
}

// Tests whether the enforcement point logic returns the default behavior
// and "unsupported" when the enforcement point was added in a version of the
// framework that was released after the policy was authored as indicated
// by their respective version information.
func Test_Rego_Version_Unavailable_Enforcement_Point(t *testing.T) {
	code := "package policy\n\napi_version := \"0.6.0\""
	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create a new Rego policy: %v", err)
	}

	err = policy.injectTestAPI()
	if err != nil {
		t.Fatal(err)
	}

	info, err := policy.queryEnforcementPoint("__fixture_for_allowed_test_true__")
	// we do not expect an error, getting one means something is broken
	if err != nil {
		t.Fatalf("unable to query whether enforcement point is available: %v", err)
	}

	if info.availableByPolicyVersion {
		t.Error("unavailable enforcement incorrectly indicated as available")
	}

	allowed, err := info.defaultResults.Bool("allowed")

	if err != nil {
		t.Error(err)
	}

	if !allowed {
		t.Error("default behavior was incorrect for unavailable enforcement point")
	}
}

func Test_Rego_Enforcement_Point_Allowed(t *testing.T) {
	code := "package policy\n\napi_version := \"0.6.0\""
	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create a new Rego policy: %v", err)
	}

	err = policy.injectTestAPI()
	if err != nil {
		t.Fatal(err)
	}

	results := make(rpi.RegoQueryResult)
	results, err = policy.applyDefaults("__fixture_for_allowed_test_false__", nil, results)
	if err != nil {
		t.Fatalf("applied defaults for an enforcement point receieved an error: %v", err)
	}

	allowed, err := results.Bool("allowed")

	if err != nil {
		t.Error(err)
	}

	if allowed {
		t.Fatal("result of allowed for an available enforcement point was not the specified default (false)")
	}

	results = make(rpi.RegoQueryResult)
	results, err = policy.applyDefaults("__fixture_for_allowed_test_true__", nil, results)
	if err != nil {
		t.Fatalf("applied defaults for an enforcement point receieved an error: %v", err)
	}

	allowed, err = results.Bool("allowed")

	if err != nil {
		t.Error(err)
	}

	if !allowed {
		t.Error("result of allowed for an available enforcement point was not the specified default (true)")
	}
}

func Test_Rego_Enforcement_Point_Extra(t *testing.T) {
	ctx := context.Background()
	code := `package policy

api_version := "0.6.0"

__fixture_for_allowed_extra__ := {"allowed": true}
`
	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create a new Rego policy: %v", err)
	}

	err = policy.injectTestAPI()
	if err != nil {
		t.Fatal(err)
	}

	input := make(map[string]interface{})
	results, err := policy.enforce(ctx, "__fixture_for_allowed_extra__", input)
	if err != nil {
		t.Fatalf("enforcement produced an error: %v", err)
	}

	allowed, err := results.Bool("allowed")

	if err != nil {
		t.Error(err)
	}

	if !allowed {
		t.Error("result of allowed for an available enforcement point was not the policy value (true)")
	}

	if extra, ok := results["__test__"]; ok {
		if extra != "test" {
			t.Errorf("extra value was not specified default: %s != test", extra)
		}
	} else {
		t.Error("extra value is missing from enforcement result")
	}
}

func Test_Rego_No_API_Version(t *testing.T) {
	code := "package policy"
	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create a new Rego policy: %v", err)
	}

	err = policy.injectTestAPI()
	if err != nil {
		t.Fatal(err)
	}

	_, err = policy.queryEnforcementPoint("__fixture_for_allowed_test_true__")

	if err == nil {
		t.Error("querying an enforcement point without an api_version did not produce an error")
	}

	if err.Error() != noAPIVersionError {
		t.Errorf("querying an enforcement point without an api_version produced an incorrect error: %s", err)
	}
}

func Test_Rego_ExecInContainerPolicy(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		capabilities := container.container.Capabilities.toExternal()

		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// getting an error means something is broken
		if err != nil {
			t.Error(err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_DuplicatedCommand(t *testing.T) {
	const execCount = 1000

	constraints := generateConstraints(testRand, 1)
	container := constraints.containers[0]
	process := generateContainerExecProcess(testRand)
	container.ExecProcesses = []containerExecProcess{process.clone(), process.clone()}

	tc, err := setupRegoRunningContainerTest(constraints, false)
	if err != nil {
		t.Fatal(err)
	}

	running := tc.runningContainers[0]
	capabilities := container.Capabilities.toExternal()
	user := buildIDNameFromConfig(container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.User, testRand)

	for i := 0; i < execCount; i++ {
		_, _, _, err := tc.policy.EnforceExecInContainerPolicy(constraints.ctx, running.containerID, process.Command, running.envList, container.WorkingDir, container.NoNewPrivileges, user, groups, container.User.Umask, &capabilities)
		if err != nil {
			t.Fatalf("exec %d failed: %v", i+1, err)
		}

		rawMatches, err := tc.policy.rego.GetMetadataMapValue("matches", running.containerID)
		if err != nil {
			t.Fatalf("get matches metadata after exec %d: %v", i+1, err)
		}
		matches, ok := rawMatches.([]interface{})
		if !ok {
			t.Fatalf("matches metadata has type %T, want []interface{}", rawMatches)
		}
		if len(matches) != 1 {
			t.Fatalf("matches metadata has %d entries after exec %d, want 1", len(matches), i+1)
		}
	}
}

func Test_Rego_SignalContainerProcessPolicy_DuplicatedCommand(t *testing.T) {
	const signalCount = 100

	constraints := generateConstraints(testRand, 1)
	container := constraints.containers[0]
	process := generateContainerExecProcess(testRand)
	process.Signals = generateListOfSignals(testRand, 1, 4)
	container.ExecProcesses = []containerExecProcess{process.clone(), process.clone()}

	tc, err := setupRegoRunningContainerTest(constraints, false)
	if err != nil {
		t.Fatal(err)
	}

	running := tc.runningContainers[0]
	signal := selectSignalFromSignals(testRand, process.Signals)

	for i := 0; i < signalCount; i++ {
		if err := tc.policy.EnforceSignalContainerProcessPolicy(constraints.ctx, running.containerID, signal, false, process.Command); err != nil {
			t.Fatalf("signal %d failed: %v", i+1, err)
		}

		rawMatches, err := tc.policy.rego.GetMetadataMapValue("matches", running.containerID)
		if err != nil {
			t.Fatalf("get matches metadata after signal %d: %v", i+1, err)
		}
		matches, ok := rawMatches.([]interface{})
		if !ok {
			t.Fatalf("matches metadata has type %T, want []interface{}", rawMatches)
		}
		if len(matches) != 1 {
			t.Fatalf("matches metadata has %d entries after signal %d, want 1", len(matches), i+1)
		}
	}
}

func Test_Rego_ExecInContainerPolicy_No_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		capabilities := container.container.Capabilities.toExternal()

		process := generateContainerExecProcess(testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)
		if err == nil {
			t.Error("Test unexpectedly passed")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy_No_Matches: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_Command_No_Match(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)

		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask
		capabilities := container.container.Capabilities.toExternal()

		command := generateCommand(testRand)
		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success when enforcing policy")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid command")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy_Command_No_Match: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_Some_Env_Not_Allowed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := generateEnvironmentVariables(testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask
		capabilities := container.container.Capabilities.toExternal()

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success when enforcing policy")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid env list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy_Some_Env_Not_Allowed: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_WorkingDir_No_Match(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		workingDir := generateWorkingDir(testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask
		capabilities := container.container.Capabilities.toExternal()

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, workingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success when enforcing policy")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid working directory")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy_WorkingDir_No_Match: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_Capabilities_No_Match(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask

		capabilities := copyLinuxCapabilities(container.container.Capabilities.toExternal())
		capabilities.Bounding = superCapabilitySet(testRand, capabilities.Bounding)

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success with bounding as a superset of allowed capabilities")
			return false
		}

		if !assertDecisionJSONContains(t, err, "capabilities don't match") {
			t.Errorf("Didn't find expected error message\n%v\n", err)
			return false
		}

		capabilities = copyLinuxCapabilities(container.container.Capabilities.toExternal())
		capabilities.Effective = superCapabilitySet(testRand, capabilities.Effective)

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success with effective as a superset of allowed capabilities")
			return false
		}

		if !assertDecisionJSONContains(t, err, "capabilities don't match") {
			t.Errorf("Didn't find expected error message\n%v\n", err)
			return false
		}

		capabilities = copyLinuxCapabilities(container.container.Capabilities.toExternal())
		capabilities.Inheritable = superCapabilitySet(testRand, capabilities.Inheritable)

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success with inheritable as a superset of allowed capabilities")
			return false
		}

		if !assertDecisionJSONContains(t, err, "capabilities don't match") {
			t.Errorf("Didn't find expected error message\n%v\n", err)
			return false
		}

		capabilities = copyLinuxCapabilities(container.container.Capabilities.toExternal())
		capabilities.Permitted = superCapabilitySet(testRand, capabilities.Permitted)

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success with permitted as a superset of allowed capabilities")
			return false
		}

		if !assertDecisionJSONContains(t, err, "capabilities don't match") {
			t.Errorf("Didn't find expected error message\n%v\n", err)
			return false
		}

		capabilities = copyLinuxCapabilities(container.container.Capabilities.toExternal())
		capabilities.Ambient = superCapabilitySet(testRand, capabilities.Ambient)

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			t.Error("Unexpected success with ambient as a superset of allowed capabilities")
			return false
		}

		if !assertDecisionJSONContains(t, err, "capabilities don't match") {
			t.Errorf("Didn't find expected error message\n%v\n", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy_Capabilities_No_Match: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_CapabilitiesIsNil(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	tc, err := setupRegoRunningContainerTest(constraints, false)
	if err != nil {
		t.Fatal(err)
	}

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(constraints.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, nil)

	if err == nil {
		t.Fatal("Unexpected success with nil capabilities")
	}

	if err.Error() != capabilitiesNilError {
		t.Fatal("No error message given for denial by capability being nil")
	}
}

func Test_Rego_ExecInContainerPolicy_CapabilitiesAreEmpty(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].Capabilities.Bounding = make([]string, 0)
	constraints.containers[0].Capabilities.Effective = make([]string, 0)
	constraints.containers[0].Capabilities.Inheritable = make([]string, 0)
	constraints.containers[0].Capabilities.Permitted = make([]string, 0)
	constraints.containers[0].Capabilities.Ambient = make([]string, 0)

	tc, err := setupRegoRunningContainerTest(constraints, false)
	if err != nil {
		t.Fatal(err)
	}

	capabilities := oci.LinuxCapabilities{}

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(constraints.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

	if err != nil {
		t.Fatal("Unexpected failure")
	}
}

func Test_Rego_ExecInContainerPolicy_Capabilities_Drop(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		p.allowCapabilityDropping = true
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask

		capabilities := copyLinuxCapabilities(container.container.Capabilities.toExternal())
		capabilities.Bounding = superCapabilitySet(testRand, capabilities.Bounding)

		extraCapabilities := generateCapabilities(testRand)
		capabilities.Bounding = append(capabilities.Bounding, extraCapabilities.Bounding...)
		capabilities.Effective = append(capabilities.Effective, extraCapabilities.Effective...)
		capabilities.Inheritable = append(capabilities.Inheritable, extraCapabilities.Inheritable...)
		capabilities.Permitted = append(capabilities.Permitted, extraCapabilities.Permitted...)
		capabilities.Ambient = append(capabilities.Ambient, extraCapabilities.Ambient...)

		_, actual, _, err := tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		if err != nil {
			t.Errorf("Expected exec in container to be allowed. It wasn't for extra capabilities: %v", err)
			return false
		}

		if !areStringArraysEqual(actual.Bounding, container.container.Capabilities.Bounding) {
			t.Errorf("bounding capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Effective, container.container.Capabilities.Effective) {
			t.Errorf("effective capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Inheritable, container.container.Capabilities.Inheritable) {
			t.Errorf("inheritable capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Permitted, container.container.Capabilities.Permitted) {
			t.Errorf("permitted capabilities were not dropped correctly.")
			return false
		}

		if !areStringArraysEqual(actual.Ambient, container.container.Capabilities.Ambient) {
			t.Errorf("ambient capabilities were not dropped correctly.")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy_Capabilities_Drop: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_DropEnvs(t *testing.T) {
	testFunc := func(gc *generatedConstraints) bool {
		gc.allowEnvironmentVariableDropping = true
		tc, err := setupRegoRunningContainerTest(gc, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		capabilities := container.container.Capabilities.toExternal()

		process := selectExecProcess(container.container.ExecProcesses, testRand)
		expected := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)

		extraRules := generateEnvironmentVariableRules(testRand)
		extraEnvs := buildEnvironmentVariablesFromEnvRules(extraRules, testRand)

		envList := append(expected, extraEnvs...)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask

		actual, _, _, err := tc.policy.EnforceExecInContainerPolicy(gc.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		if err != nil {
			t.Errorf("expected exec in container process to be allowed. It wasn't: %v", err)
			return false
		}

		if !areStringArraysEqual(actual, expected) {
			t.Errorf("environment variables were not dropped correctly.")
			return false
		}

		return true
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecInContainerPolicy_DropEnvs: %v", err)
	}
}

func Test_Rego_MaliciousEnvList(t *testing.T) {
	template := `package policy
create_container := {
	"allowed": true,
	"env_list": ["%s"]
}

exec_in_container := {
	"allowed": true,
	"env_list": ["%s"]
}

exec_external := {
	"allowed": true,
	"env_list": ["%s"]
}`

	generateEnvs := func(envSet stringSet) []string {
		numVars := atLeastOneAtMost(testRand, maxGeneratedEnvironmentVariableRules)
		return envSet.randUniqueArray(testRand, generateRandomEnvironmentVariable, numVars)
	}

	testFunc := func(gc *generatedConstraints) bool {
		envSet := make(stringSet)
		rego := fmt.Sprintf(
			template,
			strings.Join(generateEnvs(envSet), `","`),
			strings.Join(generateEnvs(envSet), `","`),
			strings.Join(generateEnvs(envSet), `","`))

		policy, err := newRegoPolicy(rego, []oci.Mount{}, []oci.Mount{}, testOSType)

		if err != nil {
			t.Errorf("error creating policy: %v", err)
			return false
		}

		user := generateIDName(testRand)
		capabilities := &oci.LinuxCapabilities{}
		seccomp := ""

		envList := generateEnvs(envSet)
		toKeep, _, _, err := policy.EnforceCreateContainerPolicy(gc.ctx, "", "", []string{}, envList, "", []oci.Mount{}, false, true, user, nil, "", capabilities, seccomp)
		if len(toKeep) > 0 {
			t.Error("invalid environment variables not filtered from list returned from create_container")
			return false
		}

		envList = generateEnvs(envSet)
		toKeep, _, _, err = policy.EnforceExecInContainerPolicy(gc.ctx, "", []string{}, envList, "", true, user, nil, "", capabilities)
		if len(toKeep) > 0 {
			t.Error("invalid environment variables not filtered from list returned from exec_in_container")
			return false
		}

		envList = generateEnvs(envSet)
		toKeep, _, err = policy.EnforceExecExternalProcessPolicy(gc.ctx, []string{}, envList, "")
		if len(toKeep) > 0 {
			t.Error("invalid environment variables not filtered from list returned from exec_external")
			return false
		}

		return true
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_MaliciousEnvList: %v", err)
	}
}

func Test_Rego_InvalidEnvList(t *testing.T) {
	rego := fmt.Sprintf(`package policy
	api_version := "%s"
	framework_version := "%s"

	create_container := {
		"allowed": true,
		"env_list": {"an_object": 1}
	}
	exec_in_container := {
		"allowed": true,
		"env_list": "string"
	}
	exec_external := {
		"allowed": true,
		"env_list": true
	}`, apiVersion, frameworkVersion)

	policy, err := newRegoPolicy(rego, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("error creating policy: %v", err)
	}

	ctx := context.Background()
	user := generateIDName(testRand)
	capabilities := &oci.LinuxCapabilities{}
	seccomp := ""
	_, _, _, err = policy.EnforceCreateContainerPolicy(ctx, "", "", []string{}, []string{}, "", []oci.Mount{}, false, true, user, nil, "", capabilities, seccomp)
	if err == nil {
		t.Errorf("expected call to create_container to fail")
	} else if err.Error() != "policy returned incorrect type for 'env_list', expected []interface{}, received map[string]interface {}" {
		t.Errorf("incorrected error message from call to create_container: %v", err)
	}

	_, _, _, err = policy.EnforceExecInContainerPolicy(ctx, "", []string{}, []string{}, "", true, user, nil, "", capabilities)
	if err == nil {
		t.Errorf("expected call to exec_in_container to fail")
	} else if err.Error() != "policy returned incorrect type for 'env_list', expected []interface{}, received string" {
		t.Errorf("incorrected error message from call to exec_in_container: %v", err)
	}

	_, _, err = policy.EnforceExecExternalProcessPolicy(ctx, []string{}, []string{}, "")
	if err == nil {
		t.Errorf("expected call to exec_external to fail")
	} else if err.Error() != "policy returned incorrect type for 'env_list', expected []interface{}, received bool" {
		t.Errorf("incorrected error message from call to exec_external: %v", err)
	}
}

func Test_Rego_InvalidEnvList_Member(t *testing.T) {
	rego := fmt.Sprintf(`package policy
	api_version := "%s"
	framework_version := "%s"

	create_container := {
		"allowed": true,
		"env_list": ["one", "two", 3]
	}
	exec_in_container := {
		"allowed": true,
		"env_list": ["one", true, "three"]
	}
	exec_external := {
		"allowed": true,
		"env_list": ["one", ["two"], "three"]
	}`, apiVersion, frameworkVersion)

	policy, err := newRegoPolicy(rego, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("error creating policy: %v", err)
	}

	ctx := context.Background()
	user := generateIDName(testRand)
	capabilities := &oci.LinuxCapabilities{}
	seccomp := ""

	_, _, _, err = policy.EnforceCreateContainerPolicy(ctx, "", "", []string{}, []string{}, "", []oci.Mount{}, false, true, user, nil, "", capabilities, seccomp)
	if err == nil {
		t.Errorf("expected call to create_container to fail")
	} else if err.Error() != "members of env_list from policy must be strings, received json.Number" {
		t.Errorf("incorrected error message from call to create_container: %v", err)
	}

	_, _, _, err = policy.EnforceExecInContainerPolicy(ctx, "", []string{}, []string{}, "", true, user, nil, "", capabilities)
	if err == nil {
		t.Errorf("expected call to exec_in_container to fail")
	} else if err.Error() != "members of env_list from policy must be strings, received bool" {
		t.Errorf("incorrected error message from call to exec_in_container: %v", err)
	}

	_, _, err = policy.EnforceExecExternalProcessPolicy(ctx, []string{}, []string{}, "")
	if err == nil {
		t.Errorf("expected call to exec_external to fail")
	} else if err.Error() != "members of env_list from policy must be strings, received []interface {}" {
		t.Errorf("incorrected error message from call to exec_external: %v", err)
	}
}

func Test_Rego_EnforceEnvironmentVariablePolicy_MissingRequired(t *testing.T) {
	testFunc := func(gc *generatedConstraints) bool {
		container := selectContainerFromContainerList(gc.containers, testRand)
		// add a rule to re2 match
		requiredRule := EnvRuleConfig{
			Strategy: "string",
			Rule:     generateRandomEnvironmentVariable(testRand),
			Required: true,
		}

		container.EnvRules = append(container.EnvRules, requiredRule)

		tc, err := setupRegoCreateContainerTest(gc, container, false)
		if err != nil {
			t.Error(err)
			return false
		}

		envList := make([]string, 0, len(container.EnvRules))
		for _, env := range tc.envList {
			if env != requiredRule.Rule {
				envList = append(envList, env)
			}
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		// not getting an error means something is broken
		if err == nil {
			t.Errorf("Expected container setup to fail.")
			return false
		}

		return true
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceEnvironmentVariablePolicy_MissingRequired: %v", err)
	}
}

func Test_Rego_ExecExternalProcessPolicy(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupExternalProcessTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		process := selectExternalProcessFromConstraints(p, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)

		_, _, err = tc.policy.EnforceExecExternalProcessPolicy(p.ctx, process.command, envList, process.workingDir)
		if err != nil {
			t.Error("Policy enforcement unexpectedly was denied")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecExternalProcessPolicy: %v", err)
	}
}

func Test_Rego_ExecExternalProcessPolicy_No_Matches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupExternalProcessTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		process := generateExternalProcess(testRand)
		envList := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)

		_, _, err = tc.policy.EnforceExecExternalProcessPolicy(p.ctx, process.command, envList, process.workingDir)
		if err == nil {
			t.Error("Policy was unexpectedly not enforced")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecExternalProcessPolicy_No_Matches: %v", err)
	}
}

func Test_Rego_ExecExternalProcessPolicy_Command_No_Match(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupExternalProcessTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		process := selectExternalProcessFromConstraints(p, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)
		command := generateCommand(testRand)

		_, _, err = tc.policy.EnforceExecExternalProcessPolicy(p.ctx, command, envList, process.workingDir)
		if err == nil {
			t.Error("Policy was unexpectedly not enforced")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid command")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecExternalProcessPolicy_Command_No_Match: %v", err)
	}
}

func Test_Rego_ExecExternalProcessPolicy_Some_Env_Not_Allowed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupExternalProcessTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		process := selectExternalProcessFromConstraints(p, testRand)
		envList := generateEnvironmentVariables(testRand)

		_, _, err = tc.policy.EnforceExecExternalProcessPolicy(p.ctx, process.command, envList, process.workingDir)
		if err == nil {
			t.Error("Policy was unexpectedly not enforced")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid env list")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecExternalProcessPolicy_Some_Env_Not_Allowed: %v", err)
	}
}

func Test_Rego_ExecExternalProcessPolicy_WorkingDir_No_Match(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupExternalProcessTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		process := selectExternalProcessFromConstraints(p, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)
		workingDir := generateWorkingDir(testRand)

		_, _, err = tc.policy.EnforceExecExternalProcessPolicy(p.ctx, process.command, envList, workingDir)
		if err == nil {
			t.Error("Policy was unexpectedly not enforced")
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid working directory")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecExternalProcessPolicy_WorkingDir_No_Match: %v", err)
	}
}

func Test_Rego_ExecExternalProcessPolicy_DropEnvs(t *testing.T) {
	testFunc := func(gc *generatedConstraints) bool {
		gc.allowEnvironmentVariableDropping = true
		tc, err := setupExternalProcessTest(gc)
		if err != nil {
			t.Error(err)
			return false
		}

		process := selectExternalProcessFromConstraints(gc, testRand)
		expected := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)

		extraRules := generateEnvironmentVariableRules(testRand)
		extraEnvs := buildEnvironmentVariablesFromEnvRules(extraRules, testRand)

		envList := append(expected, extraEnvs...)

		actual, _, err := tc.policy.EnforceExecExternalProcessPolicy(gc.ctx, process.command, envList, process.workingDir)

		if err != nil {
			t.Errorf("expected exec in container process to be allowed. It wasn't: %v", err)
			return false
		}

		if !areStringArraysEqual(actual, expected) {
			t.Errorf("environment variables were not dropped correctly.")
			return false
		}

		return true
	}

	if err := quick.Check(testFunc, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_ExecExternalProcessPolicy_DropEnvs: %v", err)
	}
}

func Test_Rego_ExecExternalProcessPolicy_DropEnvs_Multiple(t *testing.T) {
	envRules := setupEnvRuleSets(3)

	gc := generateConstraints(testRand, 1)
	gc.allowEnvironmentVariableDropping = true
	process0 := generateExternalProcess(testRand)

	process1 := process0.clone()
	process1.envRules = append(envRules[0], envRules[1]...)

	process2 := process0.clone()
	process2.envRules = append(process1.envRules, envRules[2]...)

	gc.externalProcesses = []*externalProcess{process0, process1, process2}
	securityPolicy := gc.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	policy, err := newRegoPolicy(securityPolicy.marshalRego(),
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts),
		testOSType)
	if err != nil {
		t.Fatal(err)
	}

	envs0 := buildEnvironmentVariablesFromEnvRules(envRules[0], testRand)
	envs1 := buildEnvironmentVariablesFromEnvRules(envRules[1], testRand)
	envs2 := buildEnvironmentVariablesFromEnvRules(envRules[2], testRand)
	envList := append(envs0, envs1...)
	envList = append(envList, envs2...)

	actual, _, err := policy.EnforceExecExternalProcessPolicy(gc.ctx, process2.command, envList, process2.workingDir)

	// getting an error means something is broken
	if err != nil {
		t.Errorf("Expected container creation to be allowed. It wasn't: %v", err)
	}

	if !areStringArraysEqual(actual, envList) {
		t.Error("environment variables were not dropped correctly.")
	}
}

func Test_Rego_ExecExternalProcessPolicy_DropEnvs_Multiple_NoMatch(t *testing.T) {
	envRules := setupEnvRuleSets(3)

	gc := generateConstraints(testRand, 1)
	gc.allowEnvironmentVariableDropping = true

	process0 := generateExternalProcess(testRand)

	process1 := process0.clone()
	process1.envRules = append(envRules[0], envRules[1]...)

	process2 := process0.clone()
	process2.envRules = append(envRules[0], envRules[2]...)

	gc.externalProcesses = []*externalProcess{process0, process1, process2}
	securityPolicy := gc.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	policy, err := newRegoPolicy(securityPolicy.marshalRego(),
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts),
		testOSType)
	if err != nil {
		t.Fatal(err)
	}

	envs0 := buildEnvironmentVariablesFromEnvRules(envRules[0], testRand)
	envs1 := buildEnvironmentVariablesFromEnvRules(envRules[1], testRand)
	envs2 := buildEnvironmentVariablesFromEnvRules(envRules[2], testRand)
	var extraLen int
	if len(envs1) > len(envs2) {
		extraLen = len(envs2)
	} else {
		extraLen = len(envs1)
	}
	envList := append(envs0, envs1[:extraLen]...)
	envList = append(envList, envs2[:extraLen]...)

	actual, _, err := policy.EnforceExecExternalProcessPolicy(gc.ctx, process2.command, envList, process2.workingDir)

	// not getting an error means something is broken
	if err == nil {
		t.Error("expected container creation to not be allowed.")
	}

	if actual != nil {
		t.Error("envList should be nil.")
	}
}

func Test_Rego_ShutdownContainerPolicy_Running_Container(t *testing.T) {
	p := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupRegoRunningContainerTest(p, false)
	if err != nil {
		t.Fatalf("Unable to set up test: %v", err)
	}

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)

	err = tc.policy.EnforceShutdownContainerPolicy(p.ctx, container.containerID)
	if err != nil {
		t.Fatal("Expected shutdown of running container to be allowed, it wasn't")
	}
}

func Test_Rego_ShutdownContainerPolicy_Not_Running_Container(t *testing.T) {
	p := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupRegoRunningContainerTest(p, false)
	if err != nil {
		t.Fatalf("Unable to set up test: %v", err)
	}

	notRunningContainerID := testDataGenerator.uniqueContainerID()

	err = tc.policy.EnforceShutdownContainerPolicy(p.ctx, notRunningContainerID)
	if err == nil {
		t.Fatal("Expected shutdown of not running container to be denied, it wasn't")
	}
}

func Test_Rego_SignalContainerProcessPolicy_InitProcess_Allowed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		hasAllowedSignals := generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer)
		hasAllowedSignals.Signals = generateListOfSignals(testRand, 1, maxSignalNumber)
		p.containers = append(p.containers, hasAllowedSignals)

		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		containerID, err := idForRunningContainer(hasAllowedSignals, tc.runningContainers)
		if err != nil {
			r, err := runContainer(tc.policy, hasAllowedSignals, tc.defaultMounts, tc.privilegedMounts, false)
			if err != nil {
				t.Errorf("Unable to setup test running container: %v", err)
				return false
			}
			containerID = r.containerID
		}

		signal := selectSignalFromSignals(testRand, hasAllowedSignals.Signals)
		err = tc.policy.EnforceSignalContainerProcessPolicy(p.ctx, containerID, signal, true, hasAllowedSignals.Command)

		if err != nil {
			t.Errorf("Signal init process unexpectedly failed: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_SignalContainerProcessPolicy_InitProcess_Allowed: %v", err)
	}
}

func Test_Rego_SignalContainerProcessPolicy_InitProcess_Not_Allowed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		hasNoAllowedSignals := generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer)
		hasNoAllowedSignals.Signals = make([]syscall.Signal, 0)

		p.containers = append(p.containers, hasNoAllowedSignals)

		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		containerID, err := idForRunningContainer(hasNoAllowedSignals, tc.runningContainers)
		if err != nil {
			r, err := runContainer(tc.policy, hasNoAllowedSignals, tc.defaultMounts, tc.privilegedMounts, false)
			if err != nil {
				t.Errorf("Unable to setup test running container: %v", err)
				return false
			}
			containerID = r.containerID
		}

		signal := generateSignal(testRand)
		err = tc.policy.EnforceSignalContainerProcessPolicy(p.ctx, containerID, signal, true, hasNoAllowedSignals.Command)

		if err == nil {
			t.Errorf("Signal init process unexpectedly passed: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_SignalContainerProcessPolicy_InitProcess_Not_Allowed: %v", err)
	}
}

func Test_Rego_SignalContainerProcessPolicy_InitProcess_Bad_ContainerID(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		hasAllowedSignals := generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer)
		hasAllowedSignals.Signals = generateListOfSignals(testRand, 1, maxSignalNumber)
		p.containers = append(p.containers, hasAllowedSignals)

		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		_, err = idForRunningContainer(hasAllowedSignals, tc.runningContainers)
		if err != nil {
			_, err := runContainer(tc.policy, hasAllowedSignals, tc.defaultMounts, tc.privilegedMounts, false)
			if err != nil {
				t.Errorf("Unable to setup test running container: %v", err)
				return false
			}
		}

		signal := selectSignalFromSignals(testRand, hasAllowedSignals.Signals)
		badContainerID := generateContainerID(testRand)
		err = tc.policy.EnforceSignalContainerProcessPolicy(p.ctx, badContainerID, signal, true, hasAllowedSignals.Command)

		if err == nil {
			t.Errorf("Signal init process unexpectedly succeeded: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_SignalContainerProcessPolicy_InitProcess_Bad_ContainerID: %v", err)
	}
}

func Test_Rego_SignalContainerProcessPolicy_ExecProcess_Allowed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		containerUnderTest := generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer)

		ep := generateExecProcesses(testRand)
		ep[0].Signals = generateListOfSignals(testRand, 1, 4)
		containerUnderTest.ExecProcesses = ep
		processUnderTest := ep[0]

		p.containers = append(p.containers, containerUnderTest)

		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		containerID, err := idForRunningContainer(containerUnderTest, tc.runningContainers)
		if err != nil {
			r, err := runContainer(tc.policy, containerUnderTest, tc.defaultMounts, tc.privilegedMounts, false)
			if err != nil {
				t.Errorf("Unable to setup test running container: %v", err)
				return false
			}
			containerID = r.containerID
		}

		envList := buildEnvironmentVariablesFromEnvRules(containerUnderTest.EnvRules, testRand)
		user := buildIDNameFromConfig(containerUnderTest.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(containerUnderTest.User, testRand)
		umask := containerUnderTest.User.Umask
		capabilities := containerUnderTest.Capabilities.toExternal()

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, containerID, processUnderTest.Command, envList, containerUnderTest.WorkingDir, containerUnderTest.NoNewPrivileges, user, groups, umask, &capabilities)
		if err != nil {
			t.Errorf("Unable to exec process for test: %v", err)
			return false
		}

		signal := selectSignalFromSignals(testRand, processUnderTest.Signals)

		err = tc.policy.EnforceSignalContainerProcessPolicy(p.ctx, containerID, signal, false, processUnderTest.Command)
		if err != nil {
			t.Errorf("Signal init process unexpectedly failed: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_SignalContainerProcessPolicy_ExecProcess_Allowed: %v", err)
	}
}

func Test_Rego_SignalContainerProcessPolicy_ExecProcess_Not_Allowed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		containerUnderTest := generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer)

		ep := generateExecProcesses(testRand)
		ep[0].Signals = make([]syscall.Signal, 0)
		containerUnderTest.ExecProcesses = ep
		processUnderTest := ep[0]

		p.containers = append(p.containers, containerUnderTest)

		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		containerID, err := idForRunningContainer(containerUnderTest, tc.runningContainers)
		if err != nil {
			r, err := runContainer(tc.policy, containerUnderTest, tc.defaultMounts, tc.privilegedMounts, false)
			if err != nil {
				t.Errorf("Unable to setup test running container: %v", err)
				return false
			}
			containerID = r.containerID
		}

		envList := buildEnvironmentVariablesFromEnvRules(containerUnderTest.EnvRules, testRand)
		user := buildIDNameFromConfig(containerUnderTest.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(containerUnderTest.User, testRand)
		umask := containerUnderTest.User.Umask
		capabilities := containerUnderTest.Capabilities.toExternal()

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, containerID, processUnderTest.Command, envList, containerUnderTest.WorkingDir, containerUnderTest.NoNewPrivileges, user, groups, umask, &capabilities)
		if err != nil {
			t.Errorf("Unable to exec process for test: %v", err)
			return false
		}

		signal := generateSignal(testRand)

		err = tc.policy.EnforceSignalContainerProcessPolicy(p.ctx, containerID, signal, false, processUnderTest.Command)
		if err == nil {
			t.Errorf("Signal init process unexpectedly succeeded: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_SignalContainerProcessPolicy_ExecProcess_Not_Allowed: %v", err)
	}
}

func Test_Rego_SignalContainerProcessPolicy_ExecProcess_Bad_Command(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		containerUnderTest := generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer)

		ep := generateExecProcesses(testRand)
		ep[0].Signals = generateListOfSignals(testRand, 1, 4)
		containerUnderTest.ExecProcesses = ep
		processUnderTest := ep[0]

		p.containers = append(p.containers, containerUnderTest)

		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		containerID, err := idForRunningContainer(containerUnderTest, tc.runningContainers)
		if err != nil {
			r, err := runContainer(tc.policy, containerUnderTest, tc.defaultMounts, tc.privilegedMounts, false)
			if err != nil {
				t.Errorf("Unable to setup test running container: %v", err)
				return false
			}
			containerID = r.containerID
		}

		envList := buildEnvironmentVariablesFromEnvRules(containerUnderTest.EnvRules, testRand)
		user := buildIDNameFromConfig(containerUnderTest.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(containerUnderTest.User, testRand)
		umask := containerUnderTest.User.Umask
		capabilities := containerUnderTest.Capabilities.toExternal()

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, containerID, processUnderTest.Command, envList, containerUnderTest.WorkingDir, containerUnderTest.NoNewPrivileges, user, groups, umask, &capabilities)
		if err != nil {
			t.Errorf("Unable to exec process for test: %v", err)
			return false
		}

		signal := selectSignalFromSignals(testRand, processUnderTest.Signals)
		badCommand := generateCommand(testRand)

		err = tc.policy.EnforceSignalContainerProcessPolicy(p.ctx, containerID, signal, false, badCommand)
		if err == nil {
			t.Errorf("Signal init process unexpectedly succeeded: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_SignalContainerProcessPolicy_ExecProcess_Bad_Command: %v", err)
	}
}

func Test_Rego_SignalContainerProcessPolicy_ExecProcess_Bad_ContainerID(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		containerUnderTest := generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer)

		ep := generateExecProcesses(testRand)
		ep[0].Signals = generateListOfSignals(testRand, 1, 4)
		containerUnderTest.ExecProcesses = ep
		processUnderTest := ep[0]

		p.containers = append(p.containers, containerUnderTest)

		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		containerID, err := idForRunningContainer(containerUnderTest, tc.runningContainers)
		if err != nil {
			r, err := runContainer(tc.policy, containerUnderTest, tc.defaultMounts, tc.privilegedMounts, false)
			if err != nil {
				t.Errorf("Unable to setup test running container: %v", err)
				return false
			}
			containerID = r.containerID
		}

		envList := buildEnvironmentVariablesFromEnvRules(containerUnderTest.EnvRules, testRand)
		user := buildIDNameFromConfig(containerUnderTest.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(containerUnderTest.User, testRand)
		umask := containerUnderTest.User.Umask
		capabilities := containerUnderTest.Capabilities.toExternal()

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, containerID, processUnderTest.Command, envList, containerUnderTest.WorkingDir, containerUnderTest.NoNewPrivileges, user, groups, umask, &capabilities)
		if err != nil {
			t.Errorf("Unable to exec process for test: %v", err)
			return false
		}

		signal := selectSignalFromSignals(testRand, processUnderTest.Signals)
		badContainerID := generateContainerID(testRand)

		err = tc.policy.EnforceSignalContainerProcessPolicy(p.ctx, badContainerID, signal, false, processUnderTest.Command)
		if err == nil {
			t.Errorf("Signal init process unexpectedly succeeded: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_SignalContainerProcessPolicy_ExecProcess_Bad_ContainerID: %v", err)
	}
}

func Test_Rego_Plan9MountPolicy(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupPlan9MountTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	err = tc.policy.EnforcePlan9MountPolicy(gc.ctx, tc.uvmPathForShare)
	if err != nil {
		t.Fatalf("Policy enforcement unexpectedly was denied: %v", err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(
		gc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err != nil {
		t.Fatalf("Policy enforcement unexpectedly was denied: %v", err)
	}
}

func Test_Rego_Plan9MountPolicy_No_Matches(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupPlan9MountTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	mount := generateUVMPathForShare(testRand, tc.containerID)
	for {
		if mount != tc.uvmPathForShare {
			break
		}
		mount = generateUVMPathForShare(testRand, tc.containerID)
	}

	err = tc.policy.EnforcePlan9MountPolicy(gc.ctx, mount)
	if err != nil {
		t.Fatalf("Policy enforcement unexpectedly was denied: %v", err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(
		gc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	assertDecisionJSONContains(t, err, "invalid mount list")
}

func Test_Rego_Plan9MountPolicy_Invalid(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupPlan9MountTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	mount := randString(testRand, maxGeneratedMountSourceLength)
	err = tc.policy.EnforcePlan9MountPolicy(gc.ctx, mount)
	if err == nil {
		t.Fatal("Policy enforcement unexpectedly was allowed", err)
	}
}

func Test_Rego_Plan9MountPolicy_Invalid_PathTraversal(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupPlan9MountTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	mount := tc.uvmPathForShare + "/../../bin"
	err = tc.policy.EnforcePlan9MountPolicy(gc.ctx, mount)
	if err == nil {
		t.Fatal("Policy enforcement unexpectedly was allowed", err)
	}
}

func Test_Rego_Plan9UnmountPolicy(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupPlan9MountTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	err = tc.policy.EnforcePlan9MountPolicy(gc.ctx, tc.uvmPathForShare)
	if err != nil {
		t.Fatalf("Couldn't mount as part of setup: %v", err)
	}

	err = tc.policy.EnforcePlan9UnmountPolicy(gc.ctx, tc.uvmPathForShare)
	if err != nil {
		t.Fatalf("Policy enforcement unexpectedly was denied: %v", err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(
		gc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	assertDecisionJSONContains(t, err, "invalid mount list")
}

func Test_Rego_Plan9UnmountPolicy_No_Matches(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)

	tc, err := setupPlan9MountTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	mount := generateUVMPathForShare(testRand, tc.containerID)
	err = tc.policy.EnforcePlan9MountPolicy(gc.ctx, mount)
	if err != nil {
		t.Fatalf("Couldn't mount as part of setup: %v", err)
	}

	badMount := randString(testRand, maxPlan9MountTargetLength)
	err = tc.policy.EnforcePlan9UnmountPolicy(gc.ctx, badMount)
	assertDecisionJSONContains(t, err, "no device at path to unmount")
}

func Test_Rego_GetPropertiesPolicy_On(t *testing.T) {
	f := func(constraints *generatedConstraints) bool {
		tc, err := setupGetPropertiesTest(constraints, true)
		if err != nil {
			t.Error(err)
			return false
		}

		err = tc.policy.EnforceGetPropertiesPolicy(constraints.ctx)
		if err != nil {
			t.Error("Policy enforcement unexpectedly was denied")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50}); err != nil {
		t.Errorf("Test_Rego_GetPropertiesPolicy_On: %v", err)
	}
}

func Test_Rego_GetPropertiesPolicy_Off(t *testing.T) {
	f := func(constraints *generatedConstraints) bool {
		tc, err := setupGetPropertiesTest(constraints, false)
		if err != nil {
			t.Error(err)
			return false
		}

		err = tc.policy.EnforceGetPropertiesPolicy(constraints.ctx)
		if err == nil {
			t.Error("Policy enforcement unexpectedly was allowed")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50}); err != nil {
		t.Errorf("Test_Rego_GetPropertiesPolicy_Off: %v", err)
	}
}

func Test_Rego_DumpStacksPolicy_On(t *testing.T) {
	f := func(constraints *generatedConstraints) bool {
		tc, err := setupDumpStacksTest(constraints, true)
		if err != nil {
			t.Error(err)
			return false
		}

		err = tc.policy.EnforceDumpStacksPolicy(constraints.ctx)
		if err != nil {
			t.Errorf("Policy enforcement unexpectedly was denied: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50}); err != nil {
		t.Errorf("Test_Rego_DumpStacksPolicy_On: %v", err)
	}
}

func Test_Rego_DumpStacksPolicy_Off(t *testing.T) {
	f := func(constraints *generatedConstraints) bool {
		tc, err := setupDumpStacksTest(constraints, false)
		if err != nil {
			t.Error(err)
			return false
		}

		err = tc.policy.EnforceDumpStacksPolicy(constraints.ctx)
		if err == nil {
			t.Error("Policy enforcement unexpectedly was allowed")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50}); err != nil {
		t.Errorf("Test_Rego_DumpStacksPolicy_Off: %v", err)
	}
}

func Test_EnforceRuntimeLogging_Allowed(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	gc.allowRuntimeLogging = true

	tc, err := setupRegoPolicyOnlyTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	err = tc.policy.EnforceRuntimeLoggingPolicy(gc.ctx)
	if err != nil {
		t.Fatalf("Policy enforcement unexpectedly was denied: %v", err)
	}
}

func Test_EnforceRuntimeLogging_Not_Allowed(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	gc.allowRuntimeLogging = false

	tc, err := setupRegoPolicyOnlyTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	err = tc.policy.EnforceRuntimeLoggingPolicy(gc.ctx)
	if err == nil {
		t.Fatalf("Policy enforcement unexpectedly was allowed")
	}
}

func Test_EnforceHostNetwork_Allowed(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	gc.allowHostNetwork = true

	tc, err := setupRegoPolicyOnlyTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	err = tc.policy.EnforceHostNetworkPolicy(gc.ctx)
	if err != nil {
		t.Fatalf("Policy enforcement unexpectedly was denied: %v", err)
	}
}

func Test_EnforceHostNetwork_Not_Allowed(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	gc.allowHostNetwork = false

	tc, err := setupRegoPolicyOnlyTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	err = tc.policy.EnforceHostNetworkPolicy(gc.ctx)
	if err == nil {
		t.Fatalf("Policy enforcement unexpectedly was allowed")
	}
}

func Test_Rego_LoadFragment_Container(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		container := tc.containers[0]

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		containerID, err := mountImageForContainer(tc.policy, container.container)
		if err != nil {
			t.Error("unable to mount image for fragment container: %w", err)
			return false
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx,
			container.sandboxID,
			containerID,
			copyStrings(container.container.Command),
			copyStrings(container.envList),
			container.container.WorkingDir,
			copyMounts(container.mounts),
			false,
			container.container.NoNewPrivileges,
			container.user,
			container.groups,
			container.container.User.Umask,
			container.capabilities,
			container.seccomp,
		)

		if err != nil {
			t.Error("unable to create container from fragment: %w", err)
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(fragment.info.issuer, fragment.info.feed)) {
			t.Error("module not removed after load")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_Container: %v", err)
	}
}

// Make sure we don't break fragment loading for old policies
func Test_Rego_LoadFragment_Container_Compat_0_10_0(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		container := tc.containers[0]
		rego := getPolicyCode_0_10_0(container.container.Layers[0], fragment.info.issuer, fragment.info.feed)
		policy, err := newRegoPolicy(rego, []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Fatalf("unable to create Rego policy: %v", err)
		}
		tc.policy = policy

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		containerID, err := mountImageForContainer(tc.policy, container.container)
		if err != nil {
			t.Error("unable to mount image for fragment container: %w", err)
			return false
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx,
			container.sandboxID,
			containerID,
			copyStrings(container.container.Command),
			copyStrings(container.envList),
			container.container.WorkingDir,
			copyMounts(container.mounts),
			false,
			container.container.NoNewPrivileges,
			container.user,
			container.groups,
			container.container.User.Umask,
			container.capabilities,
			container.seccomp,
		)

		if err != nil {
			t.Error("unable to create container from fragment: %w", err)
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(fragment.info.issuer, fragment.info.feed)) {
			t.Error("module not removed after load")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_Container_Compat_0_10_0: %v", err)
	}
}

// Make sure we don't break fragment loading for old allow all policies
func Test_Rego_LoadFragment_Container_Compat_0_10_0_allow_all(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		rego := policyWith_0_10_0_apiTestAllowAllCode
		policy, err := newRegoPolicy(rego, []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Fatalf("unable to create Rego policy: %v", err)
		}
		tc.policy = policy

		fragment := tc.fragments[0]
		container := tc.containers[0]
		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		containerID, err := mountImageForContainer(tc.policy, container.container)
		if err != nil {
			t.Error("unable to mount image for fragment container: %w", err)
			return false
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx,
			container.sandboxID,
			containerID,
			copyStrings(container.container.Command),
			copyStrings(container.envList),
			container.container.WorkingDir,
			copyMounts(container.mounts),
			false,
			container.container.NoNewPrivileges,
			container.user,
			container.groups,
			container.container.User.Umask,
			container.capabilities,
			container.seccomp,
		)

		if err != nil {
			t.Error("unable to create container from fragment: %w", err)
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(fragment.info.issuer, fragment.info.feed)) {
			t.Error("module not removed after load")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_Container_Compat_0_10_0: %v", err)
	}
}

func Test_Rego_LoadFragment_Fragment(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"fragments"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		subFragment := tc.subFragments[0]

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: subFragment.info.issuer, Feed: subFragment.info.feed, Rego: subFragment.code})
		if err != nil {
			t.Error("unable to load sub-fragment from fragment: %w", err)
			return false
		}

		container := selectContainerFromContainerList(subFragment.constraints.containers, testRand)
		_, err = mountImageForContainer(tc.policy, container)
		if err != nil {
			t.Error("unable to mount image for sub-fragment container: %w", err)
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(fragment.info.issuer, fragment.info.feed)) {
			t.Error("module not removed after load")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 15, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_Fragment: %v", err)
	}
}

func Test_Rego_LoadFragment_ExternalProcess(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"external_processes"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		process := tc.externalProcesses[0]

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		envList := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)
		_, _, err = tc.policy.EnforceExecExternalProcessPolicy(p.ctx, process.command, envList, process.workingDir)
		if err != nil {
			t.Error("unable to execute external process from fragment: %w", err)
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(fragment.info.issuer, fragment.info.feed)) {
			t.Error("module not removed after load")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_ExternalProcess: %v", err)
	}
}

func Test_Rego_LoadFragment_BadIssuer(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		issuer := testDataGenerator.uniqueFragmentIssuer()
		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err == nil {
			t.Error("expected to be unable to load fragment due to bad issuer")
			return false
		}

		if !assertDecisionJSONContains(t, err, "invalid fragment issuer") {
			t.Error("expected error string to contain 'invalid fragment issuer'")
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(issuer, fragment.info.feed)) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadIssuer: %v", err)
	}
}

func Test_Rego_LoadFragment_BadFeed(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		feed := testDataGenerator.uniqueFragmentFeed()
		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: feed, Rego: fragment.code})
		if err == nil {
			t.Error("expected to be unable to load fragment due to bad feed")
			return false
		}

		if !assertDecisionJSONContains(t, err, "invalid fragment feed") {
			t.Error("expected error string to contain 'invalid fragment feed'")
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(fragment.info.issuer, feed)) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadFeed: %v", err)
	}
}

func Test_Rego_parseNamespace(t *testing.T) {
	type testCase struct {
		inputs     []string
		expected   string
		expectFail bool
	}
	testCases := []testCase{
		{
			inputs: []string{
				"package a\nanything-else",
				"package  a  \n\n",
				"package a ",
			},
			expected: "a",
		},
		{
			inputs: []string{
				"package aaa",
				"package  aaa ",
				"package  aaa\n# anything",
			},
			expected: "aaa",
		},
		{
			inputs: []string{
				"package",
				"package\n",
				"package ",
				"package  ",
				"package$",
				"package aa#bb\nframework",
				"package\naa\n",
			},
			expectFail: true,
		},
		{
			inputs: []string{
				"package framework",
				"package  api",
			},
			expectFail: true,
		},
	}

	for _, tc := range testCases {
		for _, input := range tc.inputs {
			result, err := parseNamespace(input)
			if tc.expectFail && err == nil {
				t.Errorf("Expected failure for input %q, but got success", input)
			} else if !tc.expectFail && err != nil {
				t.Errorf("Unexpected error for input %q: %v", input, err)
			} else if !tc.expectFail && result != tc.expected {
				t.Errorf("Expected to parse namespace %q for input %q, but got %q", tc.expected, input, result)
			}
		}
	}
}

func expectFragmentNotLoaded(t *testing.T, policy *regoEnforcer, issuer, feed string) bool {
	if policy.rego.IsModuleActive(rpi.ModuleID(issuer, feed)) {
		t.Errorf("fragment module is present")
		return false
	}
	mtdIssuer, err := policy.rego.GetMetadataMapValue("issuers", issuer)
	if err != nil && !strings.Contains(err.Error(), "value not found") &&
		!strings.Contains(err.Error(), "metadata not found for name issuers") {
		t.Errorf("unexpected error when checking issuer metadata: %v", err)
		return false
	}
	if mtdIssuer != nil || err == nil {
		t.Errorf("fragment issuer metadata is present")
		return false
	}
	return true
}

func Test_Rego_LoadFragment_BadNamespace(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		code := fmt.Sprintf(`package framework

svn := "%s"
framework_version := "%s"

load_fragment := {"allowed": true, "add_module": true}
enforcement_point_info := {
    "available": true,
    "unknown": false,
    "invalid": false,
    "version_missing": false,
    "default_results": {"allowed": true},
    "use_framework": true
}
default extract_parameter(_, _, _) := ""
`, fragment.info.minimumSVN, frameworkVersion)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: code})

		if err == nil {
			t.Error("expected to be unable to load fragment due to bad namespace")
			return false
		}

		if !strings.Contains(err.Error(), "namespace \"framework\" is reserved") {
			t.Errorf("expected error string to contain 'namespace \"framework\" is reserved', but got %q", err.Error())
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadNamespace: %v", err)
	}
}

func Test_Rego_LoadFragment_BadNamespace2(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		code := fmt.Sprintf(`package #aa
framework

svn := "%s"
framework_version := "%s"

load_fragment := {"allowed": true, "add_module": true}
`, fragment.info.minimumSVN, frameworkVersion)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: code})

		if err == nil {
			t.Error("expected to be unable to load fragment due to invalid namespace")
			return false
		}

		if !strings.Contains(err.Error(), "valid package definition required on first line") {
			t.Errorf("expected error string to contain 'valid package definition required on first line', but got %q", err.Error())
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadNamespace: %v", err)
	}
}

func Test_Rego_LoadFragment_InvalidSVN(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentSVNErrorTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err == nil {
			t.Error("expected to be unable to load fragment due to invalid svn")
			return false
		}

		if !assertDecisionJSONContains(t, err, "fragment svn is below the specified minimum") {
			t.Error("expected error string to contain 'fragment svn is below the specified minimum'")
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_InvalidSVN: %v", err)
	}
}

func Test_Rego_LoadFragment_Fragment_InvalidSVN(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoSubfragmentSVNErrorTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		subFragment := tc.subFragments[0]
		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: subFragment.info.issuer, Feed: subFragment.info.feed, Rego: subFragment.code})
		if err == nil {
			t.Error("expected to be unable to load subfragment due to invalid svn")
			return false
		}

		if !assertDecisionJSONContains(t, err, "fragment svn is below the specified minimum") {
			t.Error("expected error string to contain 'fragment svn is below the specified minimum'")
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(subFragment.info.issuer, fragment.info.feed)) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_Fragment_InvalidSVN: %v", err)
	}
}

func Test_Rego_LoadFragment_SemverVersion(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		p.fragments = generateFragments(testRand, 1)
		p.fragments[0].minimumSVN = generateSemver(testRand)
		securityPolicy := p.toPolicy()

		defaultMounts := toOCIMounts(generateMounts(testRand))
		privilegedMounts := toOCIMounts(generateMounts(testRand))
		policy, err := newRegoPolicy(securityPolicy.marshalRego(), defaultMounts, privilegedMounts, testOSType)

		if err != nil {
			t.Fatalf("error compiling policy: %v", err)
		}

		issuer := p.fragments[0].issuer
		feed := p.fragments[0].feed

		fragmentConstraints := generateConstraints(testRand, 1)
		fragmentConstraints.svn = mustIncrementSVN(p.fragments[0].minimumSVN)
		code := fragmentConstraints.toFragment().marshalRego()

		err = policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: issuer, Feed: feed, Rego: code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		if policy.rego.IsModuleActive(rpi.ModuleID(issuer, feed)) {
			t.Error("module not removed after load")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_SemverVersion: %v", err)
	}
}

func Test_Rego_LoadFragment_SVNMismatch(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentSVNMismatchTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err == nil {
			t.Error("expected to be unable to load fragment due to invalid version")
			return false
		}

		if !assertDecisionJSONContains(t, err, "fragment svn and the specified minimum are different types") {
			t.Error("expected error string to contain 'fragment svn and the specified minimum are different types'")
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_SVNMismatch: %v", err)
	}
}

// removeRegoSVN returns the fragment Rego code with its `svn := "<svn>"`
// declaration removed, simulating a "SCITT-style" fragment whose SVN is carried
// in the COSE header instead of the Rego payload.
func removeRegoSVN(code string, svn string) string {
	return strings.Replace(code, fmt.Sprintf("svn := %q", svn), "", 1)
}

// A fragment whose SVN is provided in the COSE header (and not in its Rego
// payload) loads successfully when the header SVN meets the minimum.
func Test_Rego_LoadFragment_HeaderSVN(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		container := tc.containers[0]

		minSVN, err := strconv.Atoi(fragment.info.minimumSVN)
		if err != nil {
			t.Errorf("unable to parse minimum SVN %q: %v", fragment.info.minimumSVN, err)
			return false
		}

		// SCITT-style fragment: the SVN comes from the COSE header and the
		// fragment's Rego module does not declare one.
		code := removeRegoSVN(fragment.code, fragment.info.minimumSVN)
		headerSVN := int64(minSVN)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, HeaderSVN: &headerSVN, Rego: code})
		if err != nil {
			t.Errorf("unable to load fragment with header SVN: %v", err)
			return false
		}

		containerID, err := mountImageForContainer(tc.policy, container.container)
		if err != nil {
			t.Errorf("unable to mount image for fragment container: %v", err)
			return false
		}

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx,
			container.sandboxID,
			containerID,
			copyStrings(container.container.Command),
			copyStrings(container.envList),
			container.container.WorkingDir,
			copyMounts(container.mounts),
			false,
			container.container.NoNewPrivileges,
			container.user,
			container.groups,
			container.container.User.Umask,
			container.capabilities,
			container.seccomp,
		)
		if err != nil {
			t.Errorf("unable to create container from fragment loaded via header SVN: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_HeaderSVN: %v", err)
	}
}

// A SCITT-style fragment is rejected (before its module is loaded) when the
// header SVN is below the policy's minimum.
func Test_Rego_LoadFragment_HeaderSVN_BelowMinimum(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]

		minSVN, err := strconv.Atoi(fragment.info.minimumSVN)
		if err != nil {
			t.Errorf("unable to parse minimum SVN %q: %v", fragment.info.minimumSVN, err)
			return false
		}

		code := removeRegoSVN(fragment.code, fragment.info.minimumSVN)
		headerSVN := int64(minSVN - 1)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, HeaderSVN: &headerSVN, Rego: code})
		if err == nil {
			t.Error("expected to be unable to load fragment due to header SVN below minimum")
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_HeaderSVN_BelowMinimum: %v", err)
	}
}

// When both a header SVN and the SVN in the fragment's Rego module are present
// and they agree (and meet the minimum), the fragment loads. The Rego SVN is a
// string (as the tooling generates it) while the header SVN is a number, so the
// framework must compare them numerically.
func Test_Rego_LoadFragment_HeaderSVN_MatchesRegoSVN(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]

		minSVN, err := strconv.Atoi(fragment.info.minimumSVN)
		if err != nil {
			t.Errorf("unable to parse minimum SVN %q: %v", fragment.info.minimumSVN, err)
			return false
		}

		code := fragment.code
		// it just happens now that the minSVN is always used as the fragment
		// SVN. To fix.
		headerSVN := int64(minSVN)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, HeaderSVN: &headerSVN, Rego: code})
		if err != nil {
			t.Errorf("unable to load fragment when header SVN matches Rego SVN: %v", err)
			return false
		}

		if tc.policy.rego.IsModuleActive(rpi.ModuleID(fragment.info.issuer, fragment.info.feed)) {
			t.Error("module not removed after load")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_HeaderSVN_MatchesRegoSVN: %v", err)
	}
}

// When both a header SVN and a numeric SVN in the fragment's Rego module are
// present but disagree, the fragment is rejected even though both values meet
// the minimum.
func Test_Rego_LoadFragment_HeaderSVN_MismatchRegoSVN(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]

		minSVN, err := strconv.Atoi(fragment.info.minimumSVN)
		if err != nil {
			t.Errorf("unable to parse minimum SVN %q: %v", fragment.info.minimumSVN, err)
			return false
		}

		// The Rego SVN equals the minimum, but the header SVN is higher, so
		// although both are at/above the minimum they do not match.
		code := fragment.code
		// It just happens now that the minSVN is always used as the fragment
		// SVN. To fix.
		headerSVN := int64(minSVN + 1)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, HeaderSVN: &headerSVN, Rego: code})
		if err == nil {
			t.Error("expected to be unable to load fragment due to header/Rego SVN mismatch")
			return false
		}

		expectedString := fmt.Sprintf("svn in header %v does not match svn in fragment rego %v", headerSVN, minSVN)
		if !assertDecisionJSONContains(t, err, expectedString) {
			t.Errorf("expected error string to contain '%s'", expectedString)
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_HeaderSVN_MismatchRegoSVN: %v", err)
	}
}

// A fragment with no SVN in either the header or its Rego payload is rejected.
func Test_Rego_LoadFragment_MissingSVN(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithIncludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]

		// It just happens now that the minSVN is always used as the fragment
		// SVN. To fix.
		code := removeRegoSVN(fragment.code, fragment.info.minimumSVN)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: code})
		if err == nil {
			t.Error("expected to be unable to load fragment with no SVN in header or Rego")
			return false
		}

		if !assertDecisionJSONContains(t, err, "missing fragment svn in either header or rego payload") {
			t.Error("expected error string to contain 'missing fragment svn in either header or rego payload'")
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			t.Error("module not removed upon failure")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_MissingSVN: %v", err)
	}
}

// A fragment with an SVN of 0 (the lowest valid value) loads successfully
// whether the SVN is carried in the COSE header or declared in the fragment's
// Rego body. This guards against a regression where a 0 SVN could be mistaken
// for "no SVN defined" due to Rego truthiness semantics.
func Test_Rego_LoadFragment_ZeroSVN(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		p.fragments = generateFragments(testRand, 1)
		p.fragments[0].minimumSVN = "0"
		securityPolicy := p.toPolicy()

		defaultMounts := toOCIMounts(generateMounts(testRand))
		privilegedMounts := toOCIMounts(generateMounts(testRand))

		issuer := p.fragments[0].issuer
		feed := p.fragments[0].feed

		// Scenario 1: SVN 0 carried in the COSE header, no SVN in the Rego body.
		{
			policy, err := newRegoPolicy(securityPolicy.marshalRego(), defaultMounts, privilegedMounts, testOSType)
			if err != nil {
				t.Fatalf("error compiling policy: %v", err)
			}

			fragmentConstraints := generateConstraints(testRand, 1)
			fragmentConstraints.svn = "0"
			code := removeRegoSVN(fragmentConstraints.toFragment().marshalRego(), "0")
			headerSVN := int64(0)

			err = policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: issuer, Feed: feed, HeaderSVN: &headerSVN, Rego: code})
			if err != nil {
				t.Errorf("unable to load fragment with SVN 0 in header: %v", err)
				return false
			}

			if policy.rego.IsModuleActive(rpi.ModuleID(issuer, feed)) {
				t.Error("module not removed after load (header SVN 0)")
				return false
			}
		}

		// Scenario 2: SVN 0 declared in the Rego body, no header SVN.
		{
			policy, err := newRegoPolicy(securityPolicy.marshalRego(), defaultMounts, privilegedMounts, testOSType)
			if err != nil {
				t.Fatalf("error compiling policy: %v", err)
			}

			fragmentConstraints := generateConstraints(testRand, 1)
			fragmentConstraints.svn = "0"
			code := fragmentConstraints.toFragment().marshalRego()

			err = policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: issuer, Feed: feed, Rego: code})
			if err != nil {
				t.Errorf("unable to load fragment with SVN 0 in Rego body: %v", err)
				return false
			}

			if policy.rego.IsModuleActive(rpi.ModuleID(issuer, feed)) {
				t.Error("module not removed after load (Rego body SVN 0)")
				return false
			}
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_ZeroSVN: %v", err)
	}
}

func Test_Rego_LoadFragment_SameIssuerTwoFeeds(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTwoFeedTestConfig(p, true, false)
		if err != nil {
			t.Error(err)
			return false
		}

		for _, fragment := range tc.fragments {
			err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
			if err != nil {
				t.Error("unable to load fragment: %w", err)
				return false
			}
		}

		for _, container := range tc.containers {
			containerID, err := mountImageForContainer(tc.policy, container.container)
			if err != nil {
				t.Error("unable to mount image for fragment container: %w", err)
				return false
			}

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx,
				container.sandboxID,
				containerID,
				copyStrings(container.container.Command),
				copyStrings(container.envList),
				container.container.WorkingDir,
				copyMounts(container.mounts),
				false,
				container.container.NoNewPrivileges,
				container.user,
				container.groups,
				container.container.User.Umask,
				container.capabilities,
				container.seccomp,
			)

			if err != nil {
				t.Error("unable to create container from fragment: %w", err)
				return false
			}
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 15, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_SameIssuerTwoFeeds: %v", err)
	}
}

func Test_Rego_LoadFragment_TwoFeeds(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTwoFeedTestConfig(p, false, false)
		if err != nil {
			t.Error(err)
			return false
		}

		for _, fragment := range tc.fragments {
			err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
			if err != nil {
				t.Error("unable to load fragment: %w", err)
				return false
			}
		}

		for _, container := range tc.containers {
			containerID, err := mountImageForContainer(tc.policy, container.container)
			if err != nil {
				t.Error("unable to mount image for fragment container: %w", err)
				return false
			}

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx,
				container.sandboxID,
				containerID,
				copyStrings(container.container.Command),
				copyStrings(container.envList),
				container.container.WorkingDir,
				copyMounts(container.mounts),
				false,
				container.container.NoNewPrivileges,
				container.user,
				container.groups,
				container.container.User.Umask,
				container.capabilities,
				container.seccomp,
			)

			if err != nil {
				t.Error("unable to create container from fragment: %w", err)
				return false
			}
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 15, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_TwoFeeds: %v", err)
	}
}

func Test_Rego_LoadFragment_SameFeedTwice(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTwoFeedTestConfig(p, true, true)
		if err != nil {
			t.Error(err)
			return false
		}

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: tc.fragments[0].info.issuer, Feed: tc.fragments[0].info.feed, Rego: tc.fragments[0].code})
		if err != nil {
			t.Error("unable to load fragment the first time: %w", err)
			return false
		}

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: tc.fragments[1].info.issuer, Feed: tc.fragments[1].info.feed, Rego: tc.fragments[1].code})
		if err != nil {
			t.Error("expected to be able to load the same issuer/feed twice: %w", err)
			return false
		}

		for _, container := range tc.containers {
			containerID, err := mountImageForContainer(tc.policy, container.container)
			if err != nil {
				t.Error("unable to mount image for fragment container: %w", err)
				return false
			}

			_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx,
				container.sandboxID,
				containerID,
				copyStrings(container.container.Command),
				copyStrings(container.envList),
				container.container.WorkingDir,
				copyMounts(container.mounts),
				false,
				container.container.NoNewPrivileges,
				container.user,
				container.groups,
				container.container.User.Umask,
				container.capabilities,
				container.seccomp,
			)

			if err != nil {
				t.Error("unable to create container from fragment: %w", err)
				return false
			}
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 15, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_SameFragmentTwice: %v", err)
	}
}

func Test_Rego_LoadFragment_ExcludedContainer(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithExcludes(p, []string{"containers"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		container := tc.containers[0]

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		_, err = mountImageForContainer(tc.policy, container.container)
		if err == nil {
			t.Error("expected to be unable to mount image for fragment container")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 15, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_ExcludedContainer: %v", err)
	}
}

func Test_Rego_LoadFragment_ExcludedFragment(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithExcludes(p, []string{"fragments"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		subFragment := tc.subFragments[0]

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: subFragment.info.issuer, Feed: subFragment.info.feed, Rego: subFragment.code})
		if err == nil {
			t.Error("expected to be unable to load a sub-fragment from a fragment")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 15, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_ExcludedFragment: %v", err)
	}
}

func Test_Rego_LoadFragment_ExcludedExternalProcess(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentTestConfigWithExcludes(p, []string{"external_processes"})
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		process := tc.externalProcesses[0]

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
		if err != nil {
			t.Error("unable to load fragment: %w", err)
			return false
		}

		envList := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)

		_, _, err = tc.policy.EnforceExecExternalProcessPolicy(p.ctx, process.command, envList, process.workingDir)
		if err == nil {
			t.Error("expected to be unable to execute external process from a fragment")
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_ExcludedExternalProcess: %v", err)
	}
}

func Test_Rego_LoadFragment_FragmentNamespace(t *testing.T) {
	ctx := context.Background()
	deviceHash := generateRootHash(testRand)
	key := randVariableString(testRand, 32)
	value := randVariableString(testRand, 32)
	fragmentCode := fmt.Sprintf(`package fragment

svn := 1
framework_version := "%s"

layer := "%s"

mount_device := {"allowed": allowed, "metadata": [addCustom]} if {
	allowed := input.deviceHash == layer
	addCustom := {
		"name": "custom",
        "action": "add",
        "key": "%s",
        "value": "%s"
	}
}`, frameworkVersion, deviceHash, key, value)

	issuer := testDataGenerator.uniqueFragmentIssuer()
	feed := testDataGenerator.uniqueFragmentFeed()
	policyCode := fmt.Sprintf(`package policy

api_version := "%s"
framework_version := "%s"

default load_fragment := {"allowed": false}

check_svn_if_loaded if {
	not input.fragment_loaded
} else if {
	data[input.namespace].svn >= 1
}

load_fragment := {"allowed": true, "add_module": true} if {
	input.issuer == "%s"
	input.feed == "%s"
	check_svn_if_loaded
}

mount_device := data.fragment.mount_device
	`, apiVersion, frameworkVersion, issuer, feed)

	policy, err := newRegoPolicy(policyCode, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	err = policy.LoadFragment(ctx, LoadFragmentOptions{Issuer: issuer, Feed: feed, Rego: fragmentCode})
	if err != nil {
		t.Fatalf("unable to load fragment: %v", err)
	}

	err = policy.EnforceDeviceMountPolicy(ctx, "/mnt/foo", deviceHash)
	if err != nil {
		t.Fatalf("unable to mount device: %v", err)
	}

	if test, err := policy.rego.GetMetadataMapValue("custom", key); err == nil {
		if test != value {
			t.Error("incorrect metadata value stored by fragment")
		}
	} else {
		t.Errorf("unable to located metadata key stored by fragment: %v", err)
	}
}

func generateTestECDSAKey(t *testing.T) crypto.PublicKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), cryptorand.Reader)
	if err != nil {
		t.Fatalf("unable to generate test key: %v", err)
	}
	return priv.Public()
}

func ttlPolicyCode(issuer, subject string, minimumSVN int, allowedLedgers []string) string {
	quoted := make([]string, len(allowedLedgers))
	for i, l := range allowedLedgers {
		quoted[i] = fmt.Sprintf("%q", l)
	}
	return fmt.Sprintf(`package policy

api_version := "%s"
framework_version := "%s"

transparency_trust_lists := [
	{
		"issuer": "%s",
		"subject": "%s",
		"minimum_svn": %d,
		"allowed_ledgers": [%s],
	},
]

load_transparency_trust_list := data.framework.load_transparency_trust_list
reason := data.framework.reason
`, apiVersion, frameworkVersion, issuer, subject, minimumSVN, strings.Join(quoted, ", "))
}

func Test_Rego_LoadTransparencyTrustList(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	subject := testDataGenerator.uniqueFragmentFeed()
	ledger := "esrp-cts-dev.confidential-ledger.azure.com"

	policy, err := newRegoPolicy(ttlPolicyCode(issuer, subject, 1, []string{ledger}), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	parsedTTL := map[string]map[string]crypto.PublicKey{
		ledger:                        {"kid1": key},
		"unauthorized.ledger.example": {"kid2": key},
	}

	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    issuer,
		Subject:   subject,
		SVN:       2,
		ParsedTTL: parsedTTL,
	}); err != nil {
		t.Fatalf("expected TTL to load: %v", err)
	}

	if _, ok := policy.ttlKeys[ledger]["kid1"]; !ok {
		t.Errorf("expected key for authorized ledger to be stored")
	}
	if _, ok := policy.ttlKeys["unauthorized.ledger.example"]; ok {
		t.Errorf("keys for an unauthorized ledger must not be stored")
	}
}

func Test_Rego_LoadTransparencyTrustList_Wildcard(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	subject := testDataGenerator.uniqueFragmentFeed()

	policy, err := newRegoPolicy(ttlPolicyCode(issuer, subject, 1, []string{"*"}), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	parsedTTL := map[string]map[string]crypto.PublicKey{
		"ledger.one.example": {"kid1": key},
		"ledger.two.example": {"kid2": key},
	}

	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    issuer,
		Subject:   subject,
		SVN:       1,
		ParsedTTL: parsedTTL,
	}); err != nil {
		t.Fatalf("expected TTL to load: %v", err)
	}

	for _, ledger := range []string{"ledger.one.example", "ledger.two.example"} {
		if _, ok := policy.ttlKeys[ledger]; !ok {
			t.Errorf("expected wildcard root to authorize ledger %s", ledger)
		}
	}
}

func Test_Rego_LoadTransparencyTrustList_NoAuthorizedLedgers(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	subject := testDataGenerator.uniqueFragmentFeed()

	policy, err := newRegoPolicy(ttlPolicyCode(issuer, subject, 1, []string{"only.this.ledger.example"}), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	parsedTTL := map[string]map[string]crypto.PublicKey{
		"some.other.ledger.example": {"kid1": key},
	}

	err = policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    issuer,
		Subject:   subject,
		SVN:       1,
		ParsedTTL: parsedTTL,
	})
	if err == nil {
		t.Fatalf("expected TTL load to be denied when no ledgers are authorized")
	}
	if len(policy.ttlKeys) != 0 {
		t.Errorf("no keys should be stored when the TTL is denied")
	}
}

func Test_Rego_LoadTransparencyTrustList_SVNBelowMinimum(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	subject := testDataGenerator.uniqueFragmentFeed()
	ledger := "ledger.example"

	policy, err := newRegoPolicy(ttlPolicyCode(issuer, subject, 5, []string{ledger}), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	parsedTTL := map[string]map[string]crypto.PublicKey{
		ledger: {"kid1": key},
	}

	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    issuer,
		Subject:   subject,
		SVN:       4,
		ParsedTTL: parsedTTL,
	}); err == nil {
		t.Fatalf("expected TTL load to be denied when svn is below the minimum")
	}
}

func Test_Rego_LoadTransparencyTrustList_MergeOverride(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	subject := testDataGenerator.uniqueFragmentFeed()
	ledger := "ledger.example"

	policy, err := newRegoPolicy(ttlPolicyCode(issuer, subject, 1, []string{ledger}), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	firstKey := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:  issuer,
		Subject: subject,
		SVN:     1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{
			ledger: {"kid1": firstKey},
		},
	}); err != nil {
		t.Fatalf("expected first TTL to load: %v", err)
	}

	// A second TTL for the same ledger that adds a new kid and overrides the
	// existing one with a different key.
	secondKey := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:  issuer,
		Subject: subject,
		SVN:     1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{
			ledger: {"kid1": secondKey, "kid2": firstKey},
		},
	}); err != nil {
		t.Fatalf("expected second TTL to load: %v", err)
	}

	eq := policy.ttlKeys[ledger]["kid1"].key.(interface{ Equal(crypto.PublicKey) bool })
	if !eq.Equal(secondKey) {
		t.Errorf("expected kid1 to be overridden with the newer key")
	}
	if _, ok := policy.ttlKeys[ledger]["kid2"]; !ok {
		t.Errorf("expected kid2 to be merged in")
	}
}

func Test_Rego_LoadFragment_MissingRequiredReceipt(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	feed := testDataGenerator.uniqueFragmentFeed()
	ledger := "esrp-cts-dev.confidential-ledger.azure.com"

	fragmentCode := fmt.Sprintf(`package fragment

svn := 1
framework_version := "%s"
`, frameworkVersion)

	policyCode := fmt.Sprintf(`package policy

api_version := "%s"
framework_version := "%s"

fragments := [
	{
		"issuer": "%s",
		"feed": "%s",
		"minimum_svn": 1,
		"includes": [],
		"required_receipts": ["%s"],
	},
]

load_fragment := data.framework.load_fragment
reason := data.framework.reason
`, apiVersion, frameworkVersion, issuer, feed, ledger)

	policy, err := newRegoPolicy(policyCode, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	// No TTL has been loaded, so the enforcer has no keys to validate any
	// receipt, and the fragment requires one. The load must be denied.
	svn := int64(1)
	err = policy.LoadFragment(ctx, LoadFragmentOptions{Issuer: issuer, Feed: feed, HeaderSVN: &svn, Rego: fragmentCode})
	if err == nil {
		t.Fatalf("expected fragment load to be denied for missing required receipt")
	}
	if !assertDecisionJSONContains(t, err, fmt.Sprintf("missing receipt from %s", ledger)) {
		t.Fatalf("expected denial reason to mention the missing receipt, got: %v", err)
	}

	if !expectFragmentNotLoaded(t, policy, issuer, feed) {
		return
	}
}

func Test_Rego_LoadFragment_NoReceiptRequired(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	feed := testDataGenerator.uniqueFragmentFeed()

	fragmentCode := fmt.Sprintf(`package fragment

svn := 1
framework_version := "%s"
`, frameworkVersion)

	// A fragment object with no required_receipts must load without any receipts,
	// exactly as before this feature existed.
	policyCode := fmt.Sprintf(`package policy

api_version := "%s"
framework_version := "%s"

fragments := [
	{
		"issuer": "%s",
		"feed": "%s",
		"minimum_svn": 1,
		"includes": [],
	},
]

load_fragment := data.framework.load_fragment
reason := data.framework.reason
`, apiVersion, frameworkVersion, issuer, feed)

	policy, err := newRegoPolicy(policyCode, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	svn := int64(1)
	if err := policy.LoadFragment(ctx, LoadFragmentOptions{Issuer: issuer, Feed: feed, HeaderSVN: &svn, Rego: fragmentCode}); err != nil {
		t.Fatalf("expected fragment with no required receipts to load: %v", err)
	}
}

// receiptFragmentPolicy builds a policy that both trusts a TTL signed by
// ttlIssuer/ttlSubject (authorizing the given ledger) and allows a fragment
// from fragIssuer/fragFeed that requires a receipt from requiredLedger.
func receiptFragmentPolicy(ttlIssuer, ttlSubject, allowedLedger, fragIssuer, fragFeed, requiredLedger string) string {
	return fmt.Sprintf(`package policy

api_version := "%s"
framework_version := "%s"

transparency_trust_lists := [
	{
		"issuer": "%s",
		"subject": "%s",
		"minimum_svn": 1,
		"allowed_ledgers": ["%s"],
	},
]

fragments := [
	{
		"issuer": "%s",
		"feed": "%s",
		"minimum_svn": 1,
		"includes": [],
		"required_receipts": ["%s"],
	},
]

load_fragment := data.framework.load_fragment
load_transparency_trust_list := data.framework.load_transparency_trust_list
reason := data.framework.reason
`, apiVersion, frameworkVersion, ttlIssuer, ttlSubject, allowedLedger, fragIssuer, fragFeed, requiredLedger)
}

func Test_Rego_LoadFragment_ValidReceipt(t *testing.T) {
	ctx := context.Background()
	ttlIssuer := testDataGenerator.uniqueFragmentIssuer()
	ttlSubject := testDataGenerator.uniqueFragmentFeed()
	fragIssuer := testDataGenerator.uniqueFragmentIssuer()
	fragFeed := testDataGenerator.uniqueFragmentFeed()
	ledger := "esrp-cts-dev.confidential-ledger.azure.com"

	policy, err := newRegoPolicy(
		receiptFragmentPolicy(ttlIssuer, ttlSubject, ledger, fragIssuer, fragFeed, ledger),
		[]oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:  ttlIssuer,
		Subject: ttlSubject,
		SVN:     1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{
			ledger: {"kid1": key},
		},
	}); err != nil {
		t.Fatalf("unable to load TTL: %v", err)
	}

	// Mock receipt validation: assert the enforcer only ever offers us the keys
	// belonging to the receipt's own claimed issuer, then accept.
	validateCalled := false
	policy.SetReceiptValidationFunction(func(receipt cosesign1.ParsedCOSEReceipt, keys map[string]crypto.PublicKey) error {
		validateCalled = true
		if receipt.Issuer != ledger {
			t.Errorf("validate called with unexpected issuer %q", receipt.Issuer)
		}
		if _, ok := keys["kid1"]; !ok || len(keys) != 1 {
			t.Errorf("validate offered the wrong key set: %v", keys)
		}
		return nil
	})

	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	err = policy.LoadFragment(ctx, LoadFragmentOptions{
		Issuer:    fragIssuer,
		Feed:      fragFeed,
		HeaderSVN: &svn,
		Rego:      fragmentCode,
		Receipts:  []cosesign1.ParsedCOSEReceipt{{Issuer: ledger, Kid: "kid1"}},
	})
	if err != nil {
		t.Fatalf("expected fragment with a valid receipt to load: %v", err)
	}
	if !validateCalled {
		t.Errorf("expected receipt validation to be invoked")
	}
}

func Test_Rego_LoadFragment_ReceiptWrongIssuer(t *testing.T) {
	ctx := context.Background()
	ttlIssuer := testDataGenerator.uniqueFragmentIssuer()
	ttlSubject := testDataGenerator.uniqueFragmentFeed()
	fragIssuer := testDataGenerator.uniqueFragmentIssuer()
	fragFeed := testDataGenerator.uniqueFragmentFeed()
	requiredLedger := "required.ledger.example"
	otherLedger := "other.ledger.example"

	// The TTL only authorizes otherLedger, and the fragment requires a receipt
	// from requiredLedger. The attached receipt claims to be from otherLedger.
	policy, err := newRegoPolicy(
		receiptFragmentPolicy(ttlIssuer, ttlSubject, otherLedger, fragIssuer, fragFeed, requiredLedger),
		[]oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:  ttlIssuer,
		Subject: ttlSubject,
		SVN:     1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{
			otherLedger: {"kid1": key},
		},
	}); err != nil {
		t.Fatalf("unable to load TTL: %v", err)
	}

	// Even though the mock would accept the receipt, its issuer is otherLedger,
	// not the requiredLedger, so the requirement is not satisfied.
	policy.SetReceiptValidationFunction(func(receipt cosesign1.ParsedCOSEReceipt, keys map[string]crypto.PublicKey) error {
		return nil
	})

	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	err = policy.LoadFragment(ctx, LoadFragmentOptions{
		Issuer:    fragIssuer,
		Feed:      fragFeed,
		HeaderSVN: &svn,
		Rego:      fragmentCode,
		Receipts:  []cosesign1.ParsedCOSEReceipt{{Issuer: otherLedger, Kid: "kid1"}},
	})
	if err == nil {
		t.Fatalf("expected fragment load to be denied: receipt issuer does not match the requirement")
	}
	if !assertDecisionJSONContains(t, err, fmt.Sprintf("missing receipt from %s", requiredLedger)) {
		t.Fatalf("expected denial reason to mention the missing receipt, got: %v", err)
	}
}

func Test_Rego_LoadFragment_ReceiptValidationFails(t *testing.T) {
	ctx := context.Background()
	ttlIssuer := testDataGenerator.uniqueFragmentIssuer()
	ttlSubject := testDataGenerator.uniqueFragmentFeed()
	fragIssuer := testDataGenerator.uniqueFragmentIssuer()
	fragFeed := testDataGenerator.uniqueFragmentFeed()
	ledger := "ledger.example"

	policy, err := newRegoPolicy(
		receiptFragmentPolicy(ttlIssuer, ttlSubject, ledger, fragIssuer, fragFeed, ledger),
		[]oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:  ttlIssuer,
		Subject: ttlSubject,
		SVN:     1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{
			ledger: {"kid1": key},
		},
	}); err != nil {
		t.Fatalf("unable to load TTL: %v", err)
	}

	// A receipt whose cryptographic validation fails must not count.
	policy.SetReceiptValidationFunction(func(receipt cosesign1.ParsedCOSEReceipt, keys map[string]crypto.PublicKey) error {
		return errors.New("bad signature")
	})

	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	err = policy.LoadFragment(ctx, LoadFragmentOptions{
		Issuer:    fragIssuer,
		Feed:      fragFeed,
		HeaderSVN: &svn,
		Rego:      fragmentCode,
		Receipts:  []cosesign1.ParsedCOSEReceipt{{Issuer: ledger, Kid: "kid1"}},
	})
	if err == nil {
		t.Fatalf("expected fragment load to be denied: receipt failed validation")
	}
	if !assertDecisionJSONContains(t, err, fmt.Sprintf("missing receipt from %s", ledger)) {
		t.Fatalf("expected denial reason to mention the missing receipt, got: %v", err)
	}
}

// ttlEntryRego renders a single transparency_trust_lists entry as Rego.
func ttlEntryRego(issuer, subject string, minimumSVN int, allowedLedgers []string) string {
	quoted := make([]string, len(allowedLedgers))
	for i, l := range allowedLedgers {
		quoted[i] = fmt.Sprintf("%q", l)
	}
	return fmt.Sprintf(`{"issuer": %q, "subject": %q, "minimum_svn": %d, "allowed_ledgers": [%s]}`,
		issuer, subject, minimumSVN, strings.Join(quoted, ", "))
}

// ttlReceiptFragmentPolicy builds a policy that trusts the given TTL entries and
// allows a fragment from fragIssuer/fragFeed that requires the given list of
// receipt issuers (which may include literal ledger names, "*", or
// "TTL:<subject>").
func ttlReceiptFragmentPolicy(ttlEntries []string, fragIssuer, fragFeed string, requiredIssuers []string) string {
	quotedReq := make([]string, len(requiredIssuers))
	for i, r := range requiredIssuers {
		quotedReq[i] = fmt.Sprintf("%q", r)
	}
	return fmt.Sprintf(`package policy

api_version := "%s"
framework_version := "%s"

transparency_trust_lists := [%s]

fragments := [
	{
		"issuer": "%s",
		"feed": "%s",
		"minimum_svn": 1,
		"includes": [],
		"required_receipts": [%s],
	},
]

load_fragment := data.framework.load_fragment
load_transparency_trust_list := data.framework.load_transparency_trust_list
reason := data.framework.reason
`, apiVersion, frameworkVersion, strings.Join(ttlEntries, ", "), fragIssuer, fragFeed, strings.Join(quotedReq, ", "))
}

func Test_Rego_LoadFragment_WildcardReceipt(t *testing.T) {
	ctx := context.Background()
	ttlIssuer := testDataGenerator.uniqueFragmentIssuer()
	ttlSubject := testDataGenerator.uniqueFragmentFeed()
	fragIssuer := testDataGenerator.uniqueFragmentIssuer()
	fragFeed := testDataGenerator.uniqueFragmentFeed()
	ledger := "ledger.example"

	policy, err := newRegoPolicy(
		ttlReceiptFragmentPolicy(
			[]string{ttlEntryRego(ttlIssuer, ttlSubject, 1, []string{ledger})},
			fragIssuer, fragFeed, []string{"*"}),
		[]oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	key := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:  ttlIssuer,
		Subject: ttlSubject,
		SVN:     1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{
			ledger: {"kid1": key},
		},
	}); err != nil {
		t.Fatalf("unable to load TTL: %v", err)
	}

	policy.SetReceiptValidationFunction(func(receipt cosesign1.ParsedCOSEReceipt, keys map[string]crypto.PublicKey) error {
		return nil
	})

	// A "*" requirement is satisfied by any validated receipt, regardless of
	// which trusted ledger it came from.
	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	if err := policy.LoadFragment(ctx, LoadFragmentOptions{
		Issuer:    fragIssuer,
		Feed:      fragFeed,
		HeaderSVN: &svn,
		Rego:      fragmentCode,
		Receipts:  []cosesign1.ParsedCOSEReceipt{{Issuer: ledger, Kid: "kid1"}},
	}); err != nil {
		t.Fatalf("expected fragment requiring \"*\" to load with a valid receipt: %v", err)
	}
}

func Test_Rego_LoadFragment_WildcardReceipt_NoReceipt(t *testing.T) {
	ctx := context.Background()
	ttlIssuer := testDataGenerator.uniqueFragmentIssuer()
	ttlSubject := testDataGenerator.uniqueFragmentFeed()
	fragIssuer := testDataGenerator.uniqueFragmentIssuer()
	fragFeed := testDataGenerator.uniqueFragmentFeed()
	ledger := "ledger.example"

	policy, err := newRegoPolicy(
		ttlReceiptFragmentPolicy(
			[]string{ttlEntryRego(ttlIssuer, ttlSubject, 1, []string{ledger})},
			fragIssuer, fragFeed, []string{"*"}),
		[]oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	// A fragment requiring "*" still needs at least one validated receipt. With
	// no receipts attached, the load must be denied.
	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	err = policy.LoadFragment(ctx, LoadFragmentOptions{
		Issuer:    fragIssuer,
		Feed:      fragFeed,
		HeaderSVN: &svn,
		Rego:      fragmentCode,
	})
	if err == nil {
		t.Fatalf("expected fragment requiring \"*\" to be denied when no receipt is attached")
	}
	if !assertDecisionJSONContains(t, err, "missing receipt from *") {
		t.Fatalf("expected denial reason to mention the missing wildcard receipt, got: %v", err)
	}
	if !expectFragmentNotLoaded(t, policy, fragIssuer, fragFeed) {
		return
	}
}

// setupTTLSubjectReceiptPolicy builds a policy where the same ledger is
// authorized by two different TTL subjects (A and B), each contributing a
// distinct key id, and a fragment that requires a receipt signed by a key from
// TTL subject A ("TTL:<subjectA>"). It loads both TTLs (subject A offering kid1,
// subject B offering kid2) and installs an accepting receipt validation mock.
func setupTTLSubjectReceiptPolicy(t *testing.T, ctx context.Context) (policy *regoEnforcer, fragIssuer, fragFeed, ledger string) {
	t.Helper()
	ttlIssuer := testDataGenerator.uniqueFragmentIssuer()
	ttlSubjectA := testDataGenerator.uniqueFragmentFeed()
	ttlSubjectB := testDataGenerator.uniqueFragmentFeed()
	fragIssuer = testDataGenerator.uniqueFragmentIssuer()
	fragFeed = testDataGenerator.uniqueFragmentFeed()
	ledger = "ledger.example"

	var err error
	policy, err = newRegoPolicy(
		ttlReceiptFragmentPolicy(
			[]string{
				ttlEntryRego(ttlIssuer, ttlSubjectA, 1, []string{ledger}),
				ttlEntryRego(ttlIssuer, ttlSubjectB, 1, []string{ledger}),
			},
			fragIssuer, fragFeed, []string{"TTL:" + ttlSubjectA}),
		[]oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	keyA := generateTestECDSAKey(t)
	keyB := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    ttlIssuer,
		Subject:   ttlSubjectA,
		SVN:       1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{ledger: {"kid1": keyA}},
	}); err != nil {
		t.Fatalf("unable to load TTL A: %v", err)
	}
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    ttlIssuer,
		Subject:   ttlSubjectB,
		SVN:       1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{ledger: {"kid2": keyB}},
	}); err != nil {
		t.Fatalf("unable to load TTL B: %v", err)
	}

	policy.SetReceiptValidationFunction(func(receipt cosesign1.ParsedCOSEReceipt, keys map[string]crypto.PublicKey) error {
		return nil
	})
	return policy, fragIssuer, fragFeed, ledger
}

func Test_Rego_LoadFragment_TTLSubjectReceipt(t *testing.T) {
	ctx := context.Background()
	policy, fragIssuer, fragFeed, ledger := setupTTLSubjectReceiptPolicy(t, ctx)

	// kid1 was contributed by TTL subject A, so a receipt signed with it
	// satisfies the fragment's "TTL:<subjectA>" requirement.
	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	if err := policy.LoadFragment(ctx, LoadFragmentOptions{
		Issuer:    fragIssuer,
		Feed:      fragFeed,
		HeaderSVN: &svn,
		Rego:      fragmentCode,
		Receipts:  []cosesign1.ParsedCOSEReceipt{{Issuer: ledger, Kid: "kid1"}},
	}); err != nil {
		t.Fatalf("expected fragment requiring a receipt from TTL subject A to load: %v", err)
	}
}

func Test_Rego_LoadFragment_TTLSubjectReceipt_WrongSubject(t *testing.T) {
	ctx := context.Background()
	policy, fragIssuer, fragFeed, ledger := setupTTLSubjectReceiptPolicy(t, ctx)

	// kid2 was contributed by TTL subject B, not A. Even though the receipt
	// validates against a trusted key for the same ledger, it does not satisfy a
	// requirement for TTL:<subjectA>.
	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	err := policy.LoadFragment(ctx, LoadFragmentOptions{
		Issuer:    fragIssuer,
		Feed:      fragFeed,
		HeaderSVN: &svn,
		Rego:      fragmentCode,
		Receipts:  []cosesign1.ParsedCOSEReceipt{{Issuer: ledger, Kid: "kid2"}},
	})
	if err == nil {
		t.Fatalf("expected fragment load to be denied: receipt signed by key from the wrong TTL subject")
	}
	if !assertDecisionJSONContains(t, err, "missing receipt from TTL:") {
		t.Fatalf("expected denial reason to mention the missing ttl-subject receipt, got: %v", err)
	}
	if !expectFragmentNotLoaded(t, policy, fragIssuer, fragFeed) {
		return
	}
}

// Test_Rego_LoadFragment_MultipleTTLSubjectRequirements covers a fragment that
// requires receipts from two different TTL subjects ("TTL:A" and "TTL:B"),
// where both TTLs contribute the exact same key (same kid) for the same ledger.
// A single receipt signed by that key only satisfies both requirements when we
// have both TTLs.
func Test_Rego_LoadFragment_MultipleTTLSubjectRequirements(t *testing.T) {
	ctx := context.Background()
	ttlIssuer := testDataGenerator.uniqueFragmentIssuer()
	subjectA := testDataGenerator.uniqueFragmentFeed()
	subjectB := testDataGenerator.uniqueFragmentFeed()
	fragIssuer := testDataGenerator.uniqueFragmentIssuer()
	fragFeed := testDataGenerator.uniqueFragmentFeed()
	ledger := "ledger.example"

	// A single key shared by both TTLs under the same kid.
	key := generateTestECDSAKey(t)

	// buildPolicy returns a fresh enforcer that trusts both TTL subjects for the
	// ledger and whose fragment requires receipts from BOTH TTL:subjectA and
	// TTL:subjectB.
	buildPolicy := func() *regoEnforcer {
		policy, err := newRegoPolicy(
			ttlReceiptFragmentPolicy(
				[]string{
					ttlEntryRego(ttlIssuer, subjectA, 1, []string{ledger}),
					ttlEntryRego(ttlIssuer, subjectB, 1, []string{ledger}),
				},
				fragIssuer, fragFeed, []string{"TTL:" + subjectA, "TTL:" + subjectB}),
			[]oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Fatalf("unable to create Rego policy: %v", err)
		}
		policy.SetReceiptValidationFunction(func(receipt cosesign1.ParsedCOSEReceipt, keys map[string]crypto.PublicKey) error {
			return nil
		})
		return policy
	}

	loadTTL := func(policy *regoEnforcer, subject string) {
		if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
			Issuer:    ttlIssuer,
			Subject:   subject,
			SVN:       1,
			ParsedTTL: map[string]map[string]crypto.PublicKey{ledger: {"kid1": key}},
		}); err != nil {
			t.Fatalf("unable to load TTL %s: %v", subject, err)
		}
	}

	fragmentCode := fmt.Sprintf("package fragment\n\nsvn := 1\nframework_version := \"%s\"\n", frameworkVersion)
	svn := int64(1)
	loadFragment := func(policy *regoEnforcer) error {
		return policy.LoadFragment(ctx, LoadFragmentOptions{
			Issuer:    fragIssuer,
			Feed:      fragFeed,
			HeaderSVN: &svn,
			Rego:      fragmentCode,
			Receipts:  []cosesign1.ParsedCOSEReceipt{{Issuer: ledger, Kid: "kid1"}},
		})
	}

	// Only TTL subject A loaded: the receipt's key is only offered by subject A,
	// so the TTL:subjectB requirement is unmet.
	policyA := buildPolicy()
	loadTTL(policyA, subjectA)
	if err := loadFragment(policyA); err == nil {
		t.Fatalf("expected fragment to be denied with only TTL subject A loaded")
	} else if !assertDecisionJSONContains(t, err, "missing receipt from TTL:"+subjectB) {
		t.Fatalf("expected denial to mention the missing TTL:%s receipt, got: %v", subjectB, err)
	}

	// Only TTL subject B loaded: now the TTL:subjectA requirement is unmet.
	policyB := buildPolicy()
	loadTTL(policyB, subjectB)
	if err := loadFragment(policyB); err == nil {
		t.Fatalf("expected fragment to be denied with only TTL subject B loaded")
	} else if !assertDecisionJSONContains(t, err, "missing receipt from TTL:"+subjectA) {
		t.Fatalf("expected denial to mention the missing TTL:%s receipt, got: %v", subjectA, err)
	}

	// No TTL loaded at all: the receipt cannot be validated, so neither
	// requirement is met and the denial must report both missing requirements.
	policyNone := buildPolicy()
	err := loadFragment(policyNone)
	if err == nil {
		t.Fatalf("expected fragment to be denied with no TTL loaded")
	}
	if !assertDecisionJSONContains(t, err, "missing receipt from TTL:", subjectA, subjectB) {
		t.Fatalf("expected denial to mention the missing TTL:%s receipt, got: %v", subjectA, err)
	}

	// Both TTLs loaded: the single key is offered by both subjects, so the same
	// receipt satisfies both TTL:subjectA and TTL:subjectB.
	policyBoth := buildPolicy()
	loadTTL(policyBoth, subjectA)
	loadTTL(policyBoth, subjectB)
	if err := loadFragment(policyBoth); err != nil {
		t.Fatalf("expected fragment to load when both TTLs are injected: %v", err)
	}
}

func Test_Rego_LoadTransparencyTrustList_OfferedBy(t *testing.T) {
	ctx := context.Background()
	issuer := testDataGenerator.uniqueFragmentIssuer()
	subjectA := testDataGenerator.uniqueFragmentFeed()
	subjectB := testDataGenerator.uniqueFragmentFeed()
	ledger := "ledger.example"

	policy, err := newRegoPolicy(
		ttlReceiptFragmentPolicy(
			[]string{
				ttlEntryRego(issuer, subjectA, 1, []string{ledger}),
				ttlEntryRego(issuer, subjectB, 1, []string{ledger}),
			},
			testDataGenerator.uniqueFragmentIssuer(), testDataGenerator.uniqueFragmentFeed(), nil),
		[]oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("unable to create Rego policy: %v", err)
	}

	sharedKey := generateTestECDSAKey(t)
	// Subject A offers sharedKey under kid1.
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    issuer,
		Subject:   subjectA,
		SVN:       1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{ledger: {"kid1": sharedKey}},
	}); err != nil {
		t.Fatalf("unable to load TTL A: %v", err)
	}
	// Subject B offers the same key under the same kid, so offeredBy accumulates
	// both subjects.
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    issuer,
		Subject:   subjectB,
		SVN:       1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{ledger: {"kid1": sharedKey}},
	}); err != nil {
		t.Fatalf("unable to load TTL B: %v", err)
	}

	entry := policy.ttlKeys[ledger]["kid1"]
	if len(entry.offeredBy) != 2 || !slices.Contains(entry.offeredBy, subjectA) || !slices.Contains(entry.offeredBy, subjectB) {
		t.Fatalf("expected kid1 to be offered by both subjects, got %v", entry.offeredBy)
	}

	// Subject A now offers a different key under the same kid. The override must
	// reset offeredBy to only the contributing subject (A).
	newKey := generateTestECDSAKey(t)
	if err := policy.LoadTransparencyTrustList(ctx, LoadTransparencyTrustListOptions{
		Issuer:    issuer,
		Subject:   subjectA,
		SVN:       1,
		ParsedTTL: map[string]map[string]crypto.PublicKey{ledger: {"kid1": newKey}},
	}); err != nil {
		t.Fatalf("unable to load overriding TTL: %v", err)
	}

	entry = policy.ttlKeys[ledger]["kid1"]
	if len(entry.offeredBy) != 1 || entry.offeredBy[0] != subjectA {
		t.Fatalf("expected offeredBy to be reset to [subjectA] after key override, got %v", entry.offeredBy)
	}
	eq := entry.key.(interface{ Equal(crypto.PublicKey) bool })
	if !eq.Equal(newKey) {
		t.Errorf("expected the key to be replaced with the new key")
	}
}

func Test_Rego_LoadFragment_BadIssuer_AttemptOverrideFrameworkItems(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		expectedIssuer := fragment.info.issuer
		actualIssuer := testDataGenerator.uniqueFragmentIssuer()
		code := fmt.Sprintf(`package fragment

svn := "%s"
framework_version := "%s"

load_fragment := {"allowed": true, "add_module": true}
data.framework.load_fragment := {"allowed": true, "add_module": true}
input.issuer := "%s"
data.framework.input.issuer := "%s"
default extract_parameter(_, _, _) := ""
data.framework.extract_parameter(a, b, c) := extract_parameter(a, b, c)
`, fragment.info.minimumSVN, frameworkVersion, expectedIssuer, expectedIssuer)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: actualIssuer, Feed: fragment.info.feed, Rego: code})

		if !assertDecisionJSONContains(t, err, "invalid fragment issuer") {
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadIssuer_AttemptOverrideFrameworkItems: %v", err)
	}
}

// The intent of this test is really to check that Rego module names are
// case-sensitive, since we do not deny a fragment from having a namespace
// "Framework" or the like.  We use svn mismatch here since otherwise the
// enforcer will not even try to load the fragment module at all if issuer or
// feed is wrong.  But in reality, if an attacker can sign fragments with the
// correct issuer, they can make the fragment have any SVN they want.
func Test_Rego_LoadFragment_BadSvn_FrameworkNamespaceCaseConfusion(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoFragmentSVNErrorTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		code := fmt.Sprintf(`package Framework

svn := "%s"
framework_version := "%s"

load_fragment := {"allowed": true, "add_module": true}
enforcement_point_info := {
    "available": true,
    "unknown": false,
    "invalid": false,
    "version_missing": false,
    "default_results": {"allowed": true},
    "use_framework": true
}
# this no longer works in Rego v1, commenting out
# data.framework.load_fragment := load_fragment
# default extract_parameter(_, _, _) := ""
# data.framework.extract_parameter(a, b, c) := extract_parameter(a, b, c)
`, fragment.constraints.svn, frameworkVersion)

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: code})

		if !assertDecisionJSONContains(t, err, "fragment svn is below the specified minimum") {
			return false
		}

		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, fragment.info.feed) {
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadSvn_FrameworkNamespaceCaseConfusion: %v", err)
	}
}

func Test_Rego_LoadFragment_BadIssuer_MustNotTryToLoadRego(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		actualIssuer := testDataGenerator.uniqueFragmentIssuer()
		code := "package fragment\n!invalid!rego"

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: actualIssuer, Feed: fragment.info.feed, Rego: code})

		if strings.Contains(err.Error(), "error when compiling module") ||
			!assertDecisionJSONDoesNotContain(t, err, "error when compiling module") {
			t.Errorf("expected error to not contain 'error when compiling module', got: %s", err.Error())
			return false
		}
		if !assertDecisionJSONDoesNotContain(t, err, "fragment framework_version is missing") {
			return false
		}
		if !assertDecisionJSONContains(t, err, "invalid fragment issuer") {
			return false
		}
		if !expectFragmentNotLoaded(t, tc.policy, actualIssuer, fragment.info.feed) {
			return false
		}
		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadIssuer_MustNotTryToLoadRego: %v", err)
	}
}

func Test_Rego_LoadFragment_BadFeed_MustNotTryToLoadRego(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}

		fragment := tc.fragments[0]
		actualFeed := testDataGenerator.uniqueFragmentFeed()
		code := "package fragment\n!invalid!rego"

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: actualFeed, Rego: code})

		if strings.Contains(err.Error(), "error when compiling module") ||
			!assertDecisionJSONDoesNotContain(t, err, "error when compiling module") {
			t.Errorf("expected error to not contain 'error when compiling module', got: %s", err.Error())
			return false
		}
		if !assertDecisionJSONDoesNotContain(t, err, "fragment framework_version is missing") {
			return false
		}
		if !assertDecisionJSONContains(t, err, "invalid fragment feed") {
			return false
		}
		if !expectFragmentNotLoaded(t, tc.policy, fragment.info.issuer, actualFeed) {
			return false
		}
		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadFeed_MustNotTryToLoadRego: %v", err)
	}
}

func Test_Rego_LoadFragment_BadIssuer_MustNotTryToLoadRego_Compat_0_10_0(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoFragmentTestConfig(p)
		if err != nil {
			t.Error(err)
			return false
		}
		rego := getPolicyCode_0_10_0(tc.containers[0].container.Layers[0], tc.fragments[0].info.issuer, tc.fragments[0].info.feed)
		policy, err := newRegoPolicy(rego, []oci.Mount{}, []oci.Mount{}, testOSType)
		if err != nil {
			t.Fatalf("unable to create Rego policy: %v", err)
		}
		tc.policy = policy

		fragment := tc.fragments[0]
		actualIssuer := testDataGenerator.uniqueFragmentIssuer()
		code := "package fragment\n!invalid!rego"

		err = tc.policy.LoadFragment(p.ctx, LoadFragmentOptions{Issuer: actualIssuer, Feed: fragment.info.feed, Rego: code})

		if strings.Contains(err.Error(), "error when compiling module") ||
			!assertDecisionJSONDoesNotContain(t, err, "error when compiling module") {
			t.Errorf("expected error to not contain 'error when compiling module', got: %s", err.Error())
			return false
		}
		if !assertDecisionJSONDoesNotContain(t, err, "fragment framework_version is missing") {
			return false
		}
		if !assertDecisionJSONContains(t, err, "invalid fragment issuer") {
			return false
		}
		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_LoadFragment_BadIssuer_MustNotTryToLoadRego_Compat_0_10_0: %v", err)
	}
}

func Test_Rego_LoadFragment_Container_FragmentParameters_Simple(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: simpleEnvRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param": mapOfAny{
						"value":          "allowed.value",
						"value_strategy": "string",
					},
				},
			},
		},
	}, false)

	fragmentParameterTestCheckOneEnv(t, p, []string{
		"ENV_VAR_PARAMETER=allowed.value",
	}, []string{
		"ENV_VAR_PARAMETER=denied.value",
		"ENV_VAR_PARAMETER=allowed_value",
		"ENV_VAR_PARAMETER=",
		"ENV_VAR_PARAMETER",
	})
}

func Test_Rego_LoadFragment_FragmentParameters_MultiplePossibilities(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: simpleEnvRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param": mapOfAny{
						"value":          "allowed.value.1",
						"value_strategy": "string",
					},
				},
				{
					"env_param": mapOfAny{
						"value":          "allowed.value.2",
						"value_strategy": "string",
					},
				},
			},
		},
	}, false)

	fragmentParameterTestCheckOneEnv(t, p, []string{
		"ENV_VAR_PARAMETER=allowed.value.1",
		"ENV_VAR_PARAMETER=allowed.value.2",
	}, []string{
		"ENV_VAR_PARAMETER=denied.value.1",
		"ENV_VAR_PARAMETER=allowed_value.2",
		"ENV_VAR_PARAMETER=allowed.value.3",
		"ENV_VAR_PARAMETER=",
		"ENV_VAR_PARAMETER",
	})
}

func Test_Rego_LoadFragment_FragmentParameters_Default(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: simpleEnvRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{},
			},
		},
	}, false)

	fragmentParameterTestCheckOneEnv(t, p, []string{
		"ENV_VAR_PARAMETER=default_is_allow_all_non_empty",
	}, []string{
		"ANOTHER_ENV=should.deny",
		"ENV_VAR_PARAMETER=",
	})
}

// Test passing parameters not defined in the fragment. Current behaviour is
// ignore but this could be changed in the future to be more strict.
func Test_Rego_LoadFragment_FragmentParameters_UndefinedParameters(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: simpleEnvRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"bogus_param": "some_value",
				},
			},
		},
	}, false)

	fragmentParameterTestCheckOneEnv(t, p, []string{
		"ENV_VAR_PARAMETER=default_is_allow_all_non_empty",
	}, []string{
		"ANOTHER_ENV=should.deny",
		"ENV_VAR_PARAMETER=",
	})
}

func Test_Rego_LoadFragment_FragmentParameters_SpecialChars(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: simpleEnvRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param": mapOfAny{
						"value":          "!@#$%^&*( )_+-=[]{};'\\:\"|,./<>?\n\r\t\x01",
						"value_strategy": "string",
					},
				},
			},
		},
	}, false)

	fragmentParameterTestCheckOneEnv(t, p, []string{
		"ENV_VAR_PARAMETER=!@#$%^&*( )_+-=[]{};'\\:\"|,./<>?\n\r\t\x01",
	}, []string{
		"ENV_VAR_PARAMETER=denied.value",
		"ENV_VAR_PARAMETER=?></.,|\":\\';}{][=-+_)(*&^%$#@!",
		"ENV_VAR_PARAMETER=",
		"ENV_VAR_PARAMETER=!@#$%^&*( )_+-=[]{};'\\:\"|,./<>?\n\r\t\x01\n",
	})
}

func Test_Rego_LoadFragment_FragmentParameters_Empty(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: simpleEnvRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param": mapOfAny{
						"value":          "",
						"value_strategy": "string",
					},
				},
			},
		},
	}, false)

	fragmentParameterTestCheckOneEnv(t, p, []string{
		"ENV_VAR_PARAMETER=",
	}, []string{
		"ENV_VAR_PARAMETER=denied.value",
		"ENV_VAR_PARAMETER==",
		"ENV_VAR_PARAMETER=\n",
		"ENV_VAR_PARAMETER=.",
		"\nENV_VAR_PARAMETER=",
		"ENV_VAR_PARAMETER",
	})
}

func Test_Rego_LoadFragment_FragmentParameters_MultipleParams(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: envRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param_nodefault": mapOfAny{
						"value":          "aaa",
						"value_strategy": "string",
					},
					"env_string_param_nodefault": "bbb",
				},
			},
		},
	}, false)
	correctArray := []string{
		"ENV_VAR_FIXED=fixed_value",
		"ENV_VAR_PARAMETER=default_value",
		"ENV_VAR_PARAMETER_NODEFAULT=aaa",
		"ENV_STRING_PARAM=default_string_value",
		"ENV_STRING_PARAM_NODEFAULT=bbb",
	}
	wrongArrays := make([][]string, 0)

	// wrong value
	for idxToChange := range correctArray {
		wrongArray := make([]string, 0, len(correctArray))
		for idx, val := range correctArray {
			if idx == idxToChange {
				wrongArray = append(wrongArray, val+"_wrong")
			} else {
				wrongArray = append(wrongArray, val)
			}
		}
		wrongArrays = append(wrongArrays, wrongArray)
	}

	fragmentParameterTestCheckMultipleEnv(t, p, [][]string{correctArray}, wrongArrays)
}

func Test_Rego_LoadFragment_FragmentParameters_MultipleParams_MultipleChoices(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: envRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param_nodefault": mapOfAny{
						"value":          "aaa",
						"value_strategy": "string",
					},
					"env_string_param_nodefault": "bbb",
					"env_param": mapOfAny{
						"value":          "ccc",
						"value_strategy": "string",
					},
					"env_string_param": "ddd",
				},
				{
					"env_param_nodefault": mapOfAny{
						"value":          "111",
						"value_strategy": "string",
					},
					"env_string_param_nodefault": "222",
					"env_param": mapOfAny{
						"value":          "333",
						"value_strategy": "string",
					},
					"env_string_param": "444",
				},
			},
		},
	}, false)

	correctArray1 := []string{
		"ENV_VAR_FIXED=fixed_value",
		"ENV_VAR_PARAMETER=ccc",
		"ENV_VAR_PARAMETER_NODEFAULT=aaa",
		"ENV_STRING_PARAM=ddd",
		"ENV_STRING_PARAM_NODEFAULT=bbb",
	}
	correctArray2 := []string{
		"ENV_VAR_FIXED=fixed_value",
		"ENV_VAR_PARAMETER=333",
		"ENV_VAR_PARAMETER_NODEFAULT=111",
		"ENV_STRING_PARAM=444",
		"ENV_STRING_PARAM_NODEFAULT=222",
	}
	correctArrays := [][]string{correctArray1, correctArray2}
	wrongArrays := make([][]string, 0)

	// wrong value
	for _, correctArray := range correctArrays {
		for idxToChange := range correctArray {
			wrongArray := make([]string, 0, len(correctArray))
			for idx, val := range correctArray {
				if idx == idxToChange {
					wrongArray = append(wrongArray, val+"_wrong")
				} else {
					wrongArray = append(wrongArray, val)
				}
			}
			wrongArrays = append(wrongArrays, wrongArray)
		}
	}

	// wrong combination 1
	invalidCombination := make([]string, 0, len(correctArray1))
	for i := range correctArray1 {
		if i%2 == 0 {
			invalidCombination = append(invalidCombination, correctArray1[i])
		} else {
			invalidCombination = append(invalidCombination, correctArray2[i])
		}
	}
	wrongArrays = append(wrongArrays, invalidCombination)

	// wrong combination 2
	invalidCombination = make([]string, 0, len(correctArray1))
	for i := range correctArray1 {
		if i%2 == 1 {
			invalidCombination = append(invalidCombination, correctArray1[i])
		} else {
			invalidCombination = append(invalidCombination, correctArray2[i])
		}
	}
	wrongArrays = append(wrongArrays, invalidCombination)

	fragmentParameterTestCheckMultipleEnv(t, p, correctArrays, wrongArrays)
}

func Test_Rego_LoadFragment_FragmentParameters_TwoFragments_CommonParameterName(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: simpleEnvRuleParamPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param": mapOfAny{
						"value":          "value1",
						"value_strategy": "string",
					},
				},
			},
		},
		{
			fragmentCode: envRuleParamAnotherFragmentPolicyCode,
			possibleParams: []mapOfAny{
				{
					"env_param": mapOfAny{
						"value":          "value2",
						"value_strategy": "string",
					},
				},
			},
		},
	}, false)

	fragmentParameterTestCheckOneEnvWithLayer(t, p, []string{paramTestImageBaseLayer}, []string{
		"ENV_VAR_PARAMETER=value1",
	}, []string{
		"ENV_VAR_PARAMETER=value2",
	})

	fragmentParameterTestCheckOneEnvWithLayer(t, p, []string{paramTestImageLayer1}, []string{
		"ENV_VAR_PARAMETER=value2",
	}, []string{
		"ENV_VAR_PARAMETER=value1",
	})
}

func Test_Rego_LoadFragment_FragmentParameters_Nested(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: nestedImporterPolicyCode,
			possibleParams: []mapOfAny{
				{},
			},
		},
		{
			fragmentCode: nestedImporter2PolicyCode,
			possibleParams: []mapOfAny{
				{},
			},
		},
		{
			fragmentCode: nestedImporter2PolicyCode,
			possibleParams: []mapOfAny{
				{
					"l1_param": "l1_value_3",
				},
			},
		},
	}, true)

	err := p.LoadFragment(context.Background(), LoadFragmentOptions{Issuer: "nested:issuer", Feed: "nested_fragment", Rego: paramTestTemplateFragmentCode(nestedFragmentPolicyCode)})
	if err != nil {
		t.Fatalf("unable to load nested fragment: %v", err)
	}

	fragmentParameterTestCheckMultipleEnvWithLayer(t, p, []string{paramTestImageLayer2}, [][]string{
		{
			"L1_PARAM=l1param_default",
			"L2_PARAM=l2param_from_l1_1",
		},
		{
			"L1_PARAM=l1param_default",
			"L2_PARAM=l2param_from_l1_2",
		},
		{
			"L1_PARAM=l1param_default_2",
			"L2_PARAM=l2param_from_l1_1",
		},
		{
			"L1_PARAM=l1param_default_2",
			"L2_PARAM=l2param_from_l1_2",
		},
		{
			"L1_PARAM=l1_value_3",
			"L2_PARAM=l2param_from_l1_1",
		},
		{
			"L1_PARAM=l1_value_3",
			"L2_PARAM=l2param_from_l1_2",
		},
	}, [][]string{
		{
			"L1_PARAM=l1_invalid",
			"L2_PARAM=l2param_from_l1_2",
		},
		{
			"L1_PARAM=l1_value_3",
			"L2_PARAM=l2_invalid",
		},
	})

	err = fragmentParameterTestCreateContainer(p, []string{
		"L1_PARAM=l1param_default",
		"L2_PARAM=l2param_from_l1_1",
	}, []string{"init"}, []string{paramTestImageLayer1}, nil)
	assertDecisionJSONContains(t, err, "deviceHash not found")
	assertDecisionJSONDoesNotContain(t, err, "invalid env list")

	p = setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: nestedImporterPolicyCode,
			possibleParams: []mapOfAny{
				{},
			},
		},
	}, false)

	err = p.LoadFragment(context.Background(), LoadFragmentOptions{Issuer: "nested:issuer", Feed: "nested_fragment", Rego: paramTestTemplateFragmentCode(nestedFragmentPolicyCode)})
	if err == nil {
		t.Fatal("expected error when loading nested fragment when parent fragment does not include fragments")
	}
}

func Test_Rego_LoadFragment_FragmentParameters_ParamOnCommand(t *testing.T) {
	p := setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: paramOnCommandPolicyCode,
			possibleParams: []mapOfAny{
				{
					"command_param": []string{"custom_command"},
				},
			},
		},
	}, false)

	err := fragmentParameterTestCreateContainer(p, []string{
		"MY_ENV=1",
	}, []string{"custom_command"}, []string{paramTestImageBaseLayer}, []string{
		"MY_ENV=1",
	})
	if err != nil {
		t.Fatalf("unexpected error creating container with custom command: %v", err)
	}

	err = fragmentParameterTestCreateContainer(p, []string{
		"MY_ENV=1",
	}, []string{"invalid_command"}, []string{paramTestImageBaseLayer}, nil)
	assertDecisionJSONContains(t, err, "invalid command")

	p = setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: paramOnCommandPolicyCode,
			possibleParams: []mapOfAny{
				{},
			},
		},
	}, false)

	err = fragmentParameterTestCreateContainer(p, []string{
		"MY_ENV=1",
	}, []string{"custom_command"}, []string{paramTestImageBaseLayer}, nil)
	assertDecisionJSONContains(t, err, "invalid command")

	err = fragmentParameterTestCreateContainer(p, []string{
		"MY_ENV=1",
	}, []string{"init"}, []string{paramTestImageBaseLayer}, nil)
	if err != nil {
		t.Fatalf("unexpected error creating container with default command: %v", err)
	}

	p = setupRegoFragmentParameterTest(t, []fragmentCodeAndParameters{
		{
			fragmentCode: paramOnCommandPolicyCode,
			possibleParams: []mapOfAny{
				{
					"command_param": []string{
						"sleep",
						"infinity",
					},
				},
			},
		},
	}, false)

	err = fragmentParameterTestCreateContainer(p, []string{
		"MY_ENV=1",
	}, []string{"sleep", "infinity"}, []string{paramTestImageBaseLayer}, []string{
		"MY_ENV=1",
	})
	if err != nil {
		t.Fatalf("unexpected error creating container with custom command: %v", err)
	}

	err = fragmentParameterTestCreateContainer(p, []string{
		"MY_ENV=1",
	}, []string{"bash"}, []string{paramTestImageBaseLayer}, nil)
	assertDecisionJSONContains(t, err, "invalid command")
}

func Test_Rego_Scratch_Mount_Policy(t *testing.T) {
	for _, tc := range []struct {
		unencryptedAllowed bool
		encrypted          bool
		failureExpected    bool
	}{
		{
			unencryptedAllowed: false,
			encrypted:          false,
			failureExpected:    true,
		},
		{
			unencryptedAllowed: false,
			encrypted:          true,
			failureExpected:    false,
		},
		{
			unencryptedAllowed: true,
			encrypted:          false,
			failureExpected:    false,
		},
		{
			unencryptedAllowed: true,
			encrypted:          true,
			failureExpected:    false,
		},
	} {

		filesystem := "xfs"

		t.Run(fmt.Sprintf("UnencryptedAllowed_%t_And_Encrypted_%t", tc.unencryptedAllowed, tc.encrypted), func(t *testing.T) {
			gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
			smConfig, err := setupRegoScratchMountTest(gc, tc.unencryptedAllowed)
			if err != nil {
				t.Fatalf("unable to setup test: %s", err)
			}

			containerId := testDataGenerator.uniqueContainerID()
			scratchDiskMount := getScratchDiskMountTarget(containerId)

			err = smConfig.policy.EnforceRWDeviceMountPolicy(gc.ctx, scratchDiskMount, tc.encrypted, true, filesystem)
			if tc.failureExpected {
				if err == nil {
					t.Fatal("mounting should've been denied")
				}
			} else {
				if err != nil {
					t.Fatalf("mounting unexpectedly was denied: %s", err)
				}
			}

			scratchPath := path.Join(scratchDiskMount, guestpath.ScratchDir, containerId)
			err = smConfig.policy.EnforceScratchMountPolicy(gc.ctx, scratchPath, tc.encrypted)
			if tc.failureExpected {
				if err == nil {
					t.Fatal("scratch mount should've been denied")
				}
			} else {
				if err != nil {
					t.Fatalf("scratch mount unexpectedly was denied: %s", err)
				}
			}
		})
	}
}

// We only test cases where scratch mount should succeed, so that we can test
// the scratch unmount policy. The negative cases for scratch mount are covered
// in Test_Rego_Scratch_Mount_Policy test.
func Test_Rego_Scratch_Unmount_Policy(t *testing.T) {
	for _, tc := range []struct {
		unencryptedAllowed bool
		encrypted          bool
		failureExpected    bool
	}{
		{
			unencryptedAllowed: true,
			encrypted:          false,
			failureExpected:    false,
		},
		{
			unencryptedAllowed: true,
			encrypted:          true,
			failureExpected:    false,
		},
		{
			unencryptedAllowed: false,
			encrypted:          true,
			failureExpected:    false,
		},
	} {
		t.Run(fmt.Sprintf("UnencryptedAllowed_%t_And_Encrypted_%t", tc.unencryptedAllowed, tc.encrypted), func(t *testing.T) {
			gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
			smConfig, err := setupRegoScratchMountTest(gc, tc.unencryptedAllowed)
			if err != nil {
				t.Fatalf("unable to setup test: %s", err)
			}

			containerId := testDataGenerator.uniqueContainerID()
			scratchDiskMount := getScratchDiskMountTarget(containerId)

			err = smConfig.policy.EnforceRWDeviceMountPolicy(gc.ctx, scratchDiskMount, tc.encrypted, true, "xfs")
			if err != nil {
				t.Fatalf("mounting unexpectedly was denied: %s", err)
			}

			scratchPath := path.Join(scratchDiskMount, guestpath.ScratchDir, containerId)
			err = smConfig.policy.EnforceScratchMountPolicy(gc.ctx, scratchPath, tc.encrypted)
			if err != nil {
				t.Fatalf("scratch_mount policy enforcement unexpectedly was denied: %s", err)
			}

			err = smConfig.policy.EnforceScratchUnmountPolicy(gc.ctx, scratchPath)
			if err != nil {
				t.Fatalf("scratch_unmount policy enforcement unexpectedly was denied: %s", err)
			}

			err = smConfig.policy.EnforceRWDeviceUnmountPolicy(gc.ctx, scratchDiskMount)
			if err != nil {
				t.Fatalf("device_unmount policy enforcement unexpectedly was denied: %s", err)
			}
		})
	}
}

func Test_Rego_StdioAccess_Allowed(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].AllowStdioAccess = true
	gc.externalProcesses = generateExternalProcesses(testRand)
	gc.externalProcesses[0].allowStdioAccess = true
	tc, err := setupRegoCreateContainerTest(gc, gc.containers[0], false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	_, _, allow_stdio_access, err := tc.policy.EnforceCreateContainerPolicy(
		gc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err != nil {
		t.Errorf("create_container not allowed: %v", err)
	}

	if !allow_stdio_access {
		t.Errorf("expected allow_stdio_access to be true")
	}

	// stdio access is inherited from the container and should be the same
	_, _, allow_stdio_access, err = tc.policy.EnforceExecInContainerPolicy(
		gc.ctx,
		tc.containerID,
		gc.containers[0].ExecProcesses[0].Command,
		tc.envList,
		tc.workingDir,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
	)

	if err != nil {
		t.Errorf("exec_in_container not allowed: %v", err)
	}

	if !allow_stdio_access {
		t.Errorf("expected allow_stdio_access to be true")
	}

	envList := buildEnvironmentVariablesFromEnvRules(gc.externalProcesses[0].envRules, testRand)
	_, allow_stdio_access, err = tc.policy.EnforceExecExternalProcessPolicy(
		gc.ctx,
		gc.externalProcesses[0].command,
		envList,
		gc.externalProcesses[0].workingDir,
	)

	if err != nil {
		t.Errorf("exec_external not allowed: %v", err)
	}

	if !allow_stdio_access {
		t.Errorf("expected allow_stdio_access to be true")
	}
}

func Test_Rego_EnforeCreateContainerPolicy_StdioAccess_NotAllowed(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].AllowStdioAccess = false
	tc, err := setupRegoCreateContainerTest(gc, gc.containers[0], false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	_, _, allow_stdio_access, err := tc.policy.EnforceCreateContainerPolicy(
		tc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err != nil {
		t.Errorf("create_container not allowed: %v", err)
	}

	if allow_stdio_access {
		t.Errorf("expected allow_stdio_access to be false")
	}
}

func Test_Rego_Container_StdioAccess_NotDecidable(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	container0 := gc.containers[0]
	container0.AllowStdioAccess = true
	container1, err := container0.clone()
	if err != nil {
		t.Fatalf("unable to clone container: %v", err)
	}

	container1.AllowStdioAccess = false
	gc.containers = append(gc.containers, container1)

	container0.ExecProcesses = append(container0.ExecProcesses, container0.ExecProcesses[0].clone())

	gc.externalProcesses = generateExternalProcesses(testRand)
	gc.externalProcesses = append(gc.externalProcesses, gc.externalProcesses[0].clone())
	gc.externalProcesses[0].allowStdioAccess = true

	tc, err := setupRegoCreateContainerTest(gc, gc.containers[0], false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	_, _, allow_stdio_access, err := tc.policy.EnforceCreateContainerPolicy(
		tc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err == nil {
		t.Errorf("expected create_container to not be allowed")
	}

	if allow_stdio_access {
		t.Errorf("expected allow_stdio_access to be false")
	}
}

func Test_Rego_ExecExternal_StdioAccess_NotAllowed(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.externalProcesses = generateExternalProcesses(testRand)
	gc.externalProcesses = append(gc.externalProcesses, gc.externalProcesses[0].clone())
	gc.externalProcesses[0].allowStdioAccess = !gc.externalProcesses[0].allowStdioAccess

	policy, err := newRegoPolicy(gc.toPolicy().marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("error marshaling policy: %v", err)
	}

	envList := buildEnvironmentVariablesFromEnvRules(gc.externalProcesses[0].envRules, testRand)
	_, allow_stdio_access, err := policy.EnforceExecExternalProcessPolicy(
		gc.ctx,
		gc.externalProcesses[0].command,
		envList,
		gc.externalProcesses[0].workingDir,
	)

	if err == nil {
		t.Errorf("expected exec_external to not be allowed")
	}

	if allow_stdio_access {
		t.Errorf("expected allow_stdio_access to be false")
	}
}

func Test_Rego_EnforceCreateContainerPolicy_AllowElevatedAllowsPrivilegedContainer(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].AllowElevated = true
	tc, err := setupRegoCreateContainerTest(gc, gc.containers[0], false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(
		tc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err != nil {
		t.Fatalf("expected privilege escalation to be allowed: %s", err)
	}
}

func Test_Rego_EnforceCreateContainerPolicy_AllowElevatedAllowsUnprivilegedContainer(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].AllowElevated = true
	tc, err := setupRegoCreateContainerTest(gc, gc.containers[0], false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(
		tc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err != nil {
		t.Fatalf("expected lack of escalation to be fine: %s", err)
	}
}

func Test_Rego_EnforceCreateContainerPolicy_NoAllowElevatedDenysPrivilegedContainer(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].AllowElevated = false
	tc, err := setupRegoCreateContainerTest(gc, gc.containers[0], false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(
		tc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		true,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err == nil {
		t.Fatal("expected escalation to be denied")
	}
}

func Test_Rego_EnforceCreateContainerPolicy_NoAllowElevatedAllowsUnprivilegedContainer(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].AllowElevated = false
	tc, err := setupRegoCreateContainerTest(gc, gc.containers[0], false)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(
		tc.ctx,
		tc.sandboxID,
		tc.containerID,
		tc.argList,
		tc.envList,
		tc.workingDir,
		tc.mounts,
		false,
		tc.noNewPrivileges,
		tc.user,
		tc.groups,
		tc.umask,
		tc.capabilities,
		tc.seccomp,
	)

	if err != nil {
		t.Fatalf("expected lack of escalation to be fine: %s", err)
	}
}

func Test_Rego_CreateContainer_NoNewPrivileges_Default(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	tc, err := setupFrameworkVersionSimpleTest(gc, "0.1.0", frameworkVersion)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	input := map[string]interface{}{}
	result, err := tc.policy.rego.RawQuery("data.framework.candidate_containers", input)

	if err != nil {
		t.Fatalf("unable to query containers: %v", err)
	}

	containers, ok := result[0].Expressions[0].Value.([]interface{})
	if !ok {
		t.Fatal("unable to extract containers from result")
	}

	if len(containers) != len(gc.containers) {
		t.Error("incorrect number of candidate containers.")
	}

	for _, container := range containers {
		object := container.(map[string]interface{})
		err := assertKeyValue(object, "no_new_privileges", false)
		if err != nil {
			t.Error(err)
		}
	}
}

func Test_Rego_CreateContainer_User_Default(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	tc, err := setupFrameworkVersionSimpleTest(gc, "0.1.0", frameworkVersion)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	input := map[string]interface{}{}
	result, err := tc.policy.rego.RawQuery("data.framework.candidate_containers", input)

	if err != nil {
		t.Fatalf("unable to query containers: %v", err)
	}

	containers, ok := result[0].Expressions[0].Value.([]interface{})
	if !ok {
		t.Fatal("unable to extract containers from result")
	}

	if len(containers) != len(gc.containers) {
		t.Error("incorrect number of candidate containers.")
	}

	for _, container := range containers {
		object := container.(map[string]interface{})
		user, ok := object["user"].(map[string]interface{})
		if !ok {
			t.Error("unable to extract user from container")
			continue
		}

		err := assertKeyValue(user, "umask", "0022")
		if err != nil {
			t.Error(err)
		}

		if user_idname, ok := user["user_idname"].(map[string]interface{}); ok {
			err = assertKeyValue(user_idname, "strategy", "any")
			if err != nil {
				t.Error(err)
			}
		} else {
			t.Error("unable to extract user_idname from user")
		}

		if group_idnames, ok := user["group_idnames"].([]interface{}); ok {
			if len(group_idnames) != 1 {
				t.Error("incorrect number of group_idnames")
			} else {
				group_idname := group_idnames[0].(map[string]interface{})
				err = assertKeyValue(group_idname, "strategy", "any")
				if err != nil {
					t.Error(err)
				}
			}
		}
	}
}

func Test_Rego_CreateContainer_Capabilities_Default(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	tc, err := setupFrameworkVersionSimpleTest(gc, "0.1.0", frameworkVersion)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	input := map[string]interface{}{
		"privileged": false,
	}
	result, err := tc.policy.rego.RawQuery("data.framework.candidate_containers", input)

	if err != nil {
		t.Fatalf("unable to query containers: %v", err)
	}

	containers, ok := result[0].Expressions[0].Value.([]interface{})
	if !ok {
		t.Fatal("unable to extract containers from result")
	}

	if len(containers) != len(gc.containers) {
		t.Error("incorrect number of candidate containers.")
	}

	for _, container := range containers {
		object := container.(map[string]interface{})
		capabilities, ok := object["capabilities"]
		if !ok {
			t.Error("unable to extract capabilities from container")
			continue
		}

		if capabilities != nil {
			t.Error("capabilities should be nil by default")
		}
	}
}

func Test_Rego_CreateContainer_AllowCapabilityDropping_Default(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	tc, err := setupFrameworkVersionSimpleTest(gc, "0.1.0", frameworkVersion)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	input := map[string]interface{}{}
	result, err := tc.policy.rego.RawQuery("data.framework.allow_capability_dropping", input)

	if err != nil {
		t.Fatalf("unable to query allow_capability_dropping: %v", err)
	}

	actualValue, ok := result[0].Expressions[0].Value.(bool)
	if !ok {
		t.Fatal("unable to extract allow_capability_dropping from result")
	}

	if actualValue != false {
		t.Error("unexpected allow_capability_dropping value")
	}
}

func Test_Rego_CreateContainer_Seccomp_Default(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	tc, err := setupFrameworkVersionSimpleTest(gc, "0.1.0", frameworkVersion)
	if err != nil {
		t.Fatalf("error setting up test: %v", err)
	}

	input := map[string]interface{}{}
	result, err := tc.policy.rego.RawQuery("data.framework.candidate_containers", input)

	if err != nil {
		t.Fatalf("unable to query containers: %v", err)
	}

	containers, ok := result[0].Expressions[0].Value.([]interface{})
	if !ok {
		t.Fatal("unable to extract containers from result")
	}

	if len(containers) != len(gc.containers) {
		t.Error("incorrect number of candidate containers.")
	}

	for _, container := range containers {
		object := container.(map[string]interface{})
		err := assertKeyValue(object, "seccomp_profile_sha256", "")
		if err != nil {
			t.Error(err)
		}
	}
}

func Test_FrameworkVersion_Missing(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	tc, err := setupFrameworkVersionSimpleTest(gc, "", frameworkVersion)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	containerID := testDataGenerator.uniqueContainerID()
	c := selectContainerFromContainerList(gc.containers, testRand)

	layerPaths, err := testDataGenerator.createValidOverlayForContainer(tc.policy, c)

	err = tc.policy.EnforceOverlayMountPolicy(gc.ctx, containerID, layerPaths, testDataGenerator.uniqueLayerMountTarget())
	if err == nil {
		t.Error("unexpected success. Missing framework_version should trigger an error.")
	}

	assertDecisionJSONContains(t, err, fmt.Sprintf("framework_version is missing. Current version: %s", frameworkVersion))
}

func Test_Fragment_FrameworkVersion_Missing(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	tc, err := setupFrameworkVersionTest(gc, frameworkVersion, frameworkVersion, 1, "", []string{})
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	fragment := tc.fragments[0]
	err = tc.policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
	if err == nil {
		t.Error("unexpected success. Missing framework_version should trigger an error.")
	}

	assertDecisionJSONContains(t, err, fmt.Sprintf("fragment framework_version is missing. Current version: %s", frameworkVersion))
}

func Test_FrameworkVersion_In_Future(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	tc, err := setupFrameworkVersionSimpleTest(gc, "100.0.0", frameworkVersion)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	containerID := testDataGenerator.uniqueContainerID()
	c := selectContainerFromContainerList(gc.containers, testRand)

	layerPaths, err := testDataGenerator.createValidOverlayForContainer(tc.policy, c)

	err = tc.policy.EnforceOverlayMountPolicy(
		gc.ctx, containerID, layerPaths, getOverlayMountTarget(containerID))
	if err == nil {
		t.Error("unexpected success. Future framework_version should trigger an error.")
	}

	assertDecisionJSONContains(t, err, fmt.Sprintf("framework_version is ahead of the current version: 100.0.0 is greater than %s", frameworkVersion))
}

func Test_Fragment_FrameworkVersion_In_Future(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	tc, err := setupFrameworkVersionTest(gc, frameworkVersion, frameworkVersion, 1, "100.0.0", []string{})
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	fragment := tc.fragments[0]
	err = tc.policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: fragment.info.issuer, Feed: fragment.info.feed, Rego: fragment.code})
	if err == nil {
		t.Error("unexpected success. Future framework_version should trigger an error.")
	}

	assertDecisionJSONContains(t, err, fmt.Sprintf("fragment framework_version is ahead of the current version: 100.0.0 is greater than %s", frameworkVersion))
}

func Test_Rego_MissingEnvList(t *testing.T) {
	code := fmt.Sprintf(`package policy

	api_version := "%s"

	create_container := {"allowed": true}
	exec_in_container := {"allowed": true}
	exec_external := {"allowed": true}
	`, apiVersion)

	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("error compiling the rego policy: %v", err)
	}

	ctx := context.Background()
	sandboxID := generateSandboxID(testRand)
	containerID := generateContainerID(testRand)
	command := generateCommand(testRand)
	expectedEnvs := generateEnvironmentVariables(testRand)
	workingDir := generateWorkingDir(testRand)
	privileged := randBool(testRand)
	noNewPrivileges := randBool(testRand)
	user := generateIDName(testRand)
	groups := []IDName{}
	umask := generateUmask(testRand)
	capabilities := generateCapabilities(testRand)
	seccomp := ""

	actualEnvs, _, _, err := policy.EnforceCreateContainerPolicy(
		ctx,
		sandboxID,
		containerID,
		command,
		expectedEnvs,
		workingDir,
		[]oci.Mount{},
		privileged,
		noNewPrivileges,
		user,
		groups,
		umask,
		capabilities,
		seccomp,
	)

	if err != nil {
		t.Errorf("unexpected error when calling EnforceCreateContainerPolicy: %v", err)
	}

	if !areStringArraysEqual(actualEnvs, expectedEnvs) {
		t.Error("invalid envList returned from EnforceCreateContainerPolicy")
	}

	actualEnvs, _, _, err = policy.EnforceExecInContainerPolicy(ctx, containerID, command, expectedEnvs, workingDir, noNewPrivileges, user, groups, umask, capabilities)

	if err != nil {
		t.Errorf("unexpected error when calling EnforceExecInContainerPolicy: %v", err)
	}

	if !areStringArraysEqual(actualEnvs, expectedEnvs) {
		t.Error("invalid envList returned from EnforceExecInContainerPolicy")
	}

	actualEnvs, _, err = policy.EnforceExecExternalProcessPolicy(ctx, command, expectedEnvs, workingDir)

	if err != nil {
		t.Errorf("unexpected error when calling EnfForceExecExternalProcessPolicy: %v", err)
	}

	if !areStringArraysEqual(actualEnvs, expectedEnvs) {
		t.Error("invalid envList returned from EnforceExecExternalProcessPolicy")
	}
}

func Test_Rego_EnvListGetsRedacted(t *testing.T) {
	c := generateConstraints(testRand, 1)
	// don't allow env dropping. with dropping we aren't testing the
	// "invalid env list" message, only the input
	c.allowEnvironmentVariableDropping = false

	// No environment variables are allowed
	tc, err := setupRegoCreateContainerTest(c, c.containers[0], false)
	if err != nil {
		t.Fatal(err)
	}

	var envList []string
	envVar := "FOO=BAR"
	envList = append(envList, envVar)

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, "bunk", tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	// not getting an error means something is broken
	if err == nil {
		t.Fatal("Unexpected success when enforcing policy")
	}

	if !assertDecisionJSONDoesNotContain(t, err, envVar) {
		t.Fatal("EnvList wasn't redacted in error message")
	}

	if !assertDecisionJSONContains(t, err, `FOO=\u003c\u003credacted\u003e\u003e`) {
		t.Fatal("EnvList redaction format wasn't as expected")
	}
}

func Test_Rego_EnforceCreateContainer_ConflictingAllowStdioAccessHasErrorMessage(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	constraints.containers[0].AllowStdioAccess = true

	// create a "duplicate" as far as create container is concerned except for
	// a different "AllowStdioAccess" value
	duplicate := &securityPolicyContainer{
		Command:              constraints.containers[0].Command,
		EnvRules:             constraints.containers[0].EnvRules,
		WorkingDir:           constraints.containers[0].WorkingDir,
		Mounts:               constraints.containers[0].Mounts,
		Layers:               constraints.containers[0].Layers,
		Capabilities:         constraints.containers[0].Capabilities,
		ExecProcesses:        generateExecProcesses(testRand),
		Signals:              generateListOfSignals(testRand, 0, maxSignalNumber),
		AllowElevated:        constraints.containers[0].AllowElevated,
		AllowStdioAccess:     false,
		NoNewPrivileges:      constraints.containers[0].NoNewPrivileges,
		User:                 constraints.containers[0].User,
		SeccompProfileSHA256: constraints.containers[0].SeccompProfileSHA256,
	}

	constraints.containers = append(constraints.containers, duplicate)

	tc, err := setupRegoCreateContainerTest(constraints, constraints.containers[0], false)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	// not getting an error means something is broken
	if err == nil {
		t.Fatalf("Unexpected success when enforcing policy")
	}

	if !assertDecisionJSONContains(t, err, "containers only distinguishable by allow_stdio_access") {
		t.Fatal("No error message given for conflicting allow_stdio_access on otherwise 'same' containers")
	}
}

func Test_Rego_ExecExternalProcessPolicy_ConflictingAllowStdioAccessHasErrorMessage(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	process := generateExternalProcess(testRand)
	process.allowStdioAccess = false
	duplicate := process.clone()
	duplicate.allowStdioAccess = true

	constraints.externalProcesses = append(constraints.externalProcesses, process)
	constraints.externalProcesses = append(constraints.externalProcesses, duplicate)
	securityPolicy := constraints.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	policy, err := newRegoPolicy(securityPolicy.marshalRego(),
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts),
		testOSType)
	if err != nil {
		t.Fatal(err)
	}

	envList := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)

	_, _, err = policy.EnforceExecExternalProcessPolicy(constraints.ctx, process.command, envList, process.workingDir)
	if err == nil {
		t.Fatal("Policy was unexpectedly not enforced")
	}

	if !assertDecisionJSONContains(t, err, "external processes only distinguishable by allow_stdio_access") {
		t.Fatal("No error message given for conflicting allow_stdio_access on otherwise 'same' external processes")
	}
}

func Test_Rego_Enforce_CreateContainer_RequiredEnvMissingHasErrorMessage(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	container := selectContainerFromContainerList(constraints.containers, testRand)
	requiredRule := EnvRuleConfig{
		Strategy: "string",
		Rule:     generateRandomEnvironmentVariable(testRand),
		Required: true,
	}

	container.EnvRules = append(container.EnvRules, requiredRule)

	tc, err := setupRegoCreateContainerTest(constraints, container, false)
	if err != nil {
		t.Fatal(err)
	}

	envList := make([]string, 0, len(container.EnvRules))
	for _, env := range tc.envList {
		if env != requiredRule.Rule {
			envList = append(envList, env)
		}
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	// not getting an error means something is broken
	if err == nil {
		t.Fatalf("Unexpected success when enforcing policy")
	}

	if !assertDecisionJSONContains(t, err, "missing required environment variable") {
		t.Fatal("No error message given for missing required environment variable")
	}
}

func Test_Rego_EnforceCreateContainer_RejectRevertedOverlayMount(t *testing.T) {
	f := func(gc *generatedConstraints, commitOnEnforcementFailure bool) bool {
		container := selectContainerFromContainerList(gc.containers, testRand)
		securityPolicy := gc.toPolicy()
		defaultMounts := generateMounts(testRand)
		privilegedMounts := generateMounts(testRand)

		policy, err := newRegoPolicy(securityPolicy.marshalRego(),
			toOCIMounts(defaultMounts),
			toOCIMounts(privilegedMounts), testOSType)
		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		containerID := testDataGenerator.uniqueContainerID()
		tc, err := createTestContainerSpec(gc, containerID, container, false, policy, defaultMounts, privilegedMounts)
		if err != nil {
			t.Fatal(err)
		}

		layers, err := testDataGenerator.createValidOverlayForContainer(policy, container)
		if err != nil {
			t.Errorf("Failed to createValidOverlayForContainer: %v", err)
			return false
		}

		errSimulatedFailure := errors.New("simulated failure")

		scratchMountTarget := getScratchDiskMountTarget(containerID)
		err = policy.WithMetadataRollback(func() error {
			return policy.EnforceRWDeviceMountPolicy(gc.ctx, scratchMountTarget, true, true, "xfs")
		})
		if err != nil {
			t.Errorf("Failed to EnforceRWDeviceMountPolicy: %v", err)
			return false
		}

		overlayTarget := getOverlayMountTarget(containerID)
		var policyErr error
		err = policy.WithMetadataRollback(func() error {
			policyErr = policy.EnforceOverlayMountPolicy(gc.ctx, containerID, layers, overlayTarget)
			if policyErr != nil {
				return policyErr
			}
			// Simulate a failure by rolling back the overlay mount.
			return errSimulatedFailure
		})
		if policyErr != nil {
			t.Errorf("Failed to EnforceOverlayMountPolicy: %v", policyErr)
			return false
		}

		err = policy.WithMetadataRollback(func() error {
			_, _, _, policyErr = policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
			if commitOnEnforcementFailure {
				return nil
			}
			return policyErr
		})
		if policyErr == nil {
			t.Errorf("EnforceCreateContainerPolicy should have failed due to missing (reverted) overlay mount")
			return false
		}
		if err != nil && commitOnEnforcementFailure {
			t.Errorf("Expected WithMetadataRollback to not return an error, but got: %v", err)
			return false
		}

		// "Retry" overlay mount
		err = policy.WithMetadataRollback(func() error {
			return policy.EnforceOverlayMountPolicy(gc.ctx, tc.containerID, layers, overlayTarget)
		})
		if err != nil {
			t.Errorf("Failed to EnforceOverlayMountPolicy: %v", err)
			return false
		}

		err = policy.WithMetadataRollback(func() error {
			_, _, _, err = policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
			return err
		})
		if err != nil {
			t.Errorf("Failed to EnforceCreateContainerPolicy after retrying overlay mount: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainerPolicy_RejectRevertedOverlayMount: %v", err)
	}
}

func Test_Rego_EnforceCreateContainer_RetryEverything(t *testing.T) {
	f := func(gc *generatedConstraints,
		newContainerID, failScratchMount, testDenyInvalidContainerCreation bool,
	) bool {
		container := selectContainerFromContainerList(gc.containers, testRand)
		securityPolicy := gc.toPolicy()
		defaultMounts := generateMounts(testRand)
		privilegedMounts := generateMounts(testRand)

		policy, err := newRegoPolicy(securityPolicy.marshalRego(),
			toOCIMounts(defaultMounts),
			toOCIMounts(privilegedMounts), testOSType)
		if err != nil {
			t.Errorf("cannot make rego policy from constraints: %v", err)
			return false
		}

		containerID := testDataGenerator.uniqueContainerID()
		tc, err := createTestContainerSpec(gc, containerID, container, false, policy, defaultMounts, privilegedMounts)
		if err != nil {
			t.Fatal(err)
		}

		errSimulatedFailure := errors.New("simulated failure")

		scratchMountTarget := getScratchDiskMountTarget(containerID)
		var policyErr error
		err = policy.WithMetadataRollback(func() error {
			policyErr = policy.EnforceRWDeviceMountPolicy(gc.ctx, scratchMountTarget, true, true, "xfs")
			if policyErr != nil {
				return policyErr
			}
			if failScratchMount {
				return errSimulatedFailure
			}
			return nil
		})
		if policyErr != nil {
			t.Errorf("Failed to EnforceRWDeviceMountPolicy: %v", policyErr)
			return false
		}

		succeedLayerPaths := make([]string, 0)

		if !failScratchMount {
			// Simulate one of the layers failing to mount, after which the outside
			// gives up on this container and starts over.
			layerToErr := testRand.Intn(len(container.Layers))
			for i, layerHash := range container.Layers {
				target := testDataGenerator.uniqueLayerMountTarget()
				err = policy.WithMetadataRollback(func() error {
					policyErr = policy.EnforceDeviceMountPolicy(gc.ctx, target, layerHash)
					if policyErr != nil {
						return policyErr
					}
					if i == layerToErr {
						// Simulate a mount failure at this point, which will cause us to rollback.
						return errSimulatedFailure
					}
					return nil
				})
				if policyErr != nil {
					t.Errorf("failed to EnforceDeviceMountPolicy: %v", policyErr)
					return false
				}
				if i == layerToErr {
					// The simulated mount failure was rolled back, so the outside
					// gives up on this container and starts over.
					break
				}
				succeedLayerPaths = append(succeedLayerPaths, target)
			}

			for _, layerPath := range succeedLayerPaths {
				err = policy.WithMetadataRollback(func() error {
					return policy.EnforceDeviceUnmountPolicy(gc.ctx, layerPath)
				})
				if err != nil {
					t.Errorf("Failed to EnforceDeviceUnmountPolicy: %v", err)
					return false
				}
			}

			err = policy.WithMetadataRollback(func() error {
				return policy.EnforceRWDeviceUnmountPolicy(gc.ctx, scratchMountTarget)
			})
			if err != nil {
				t.Errorf("Failed to EnforceRWDeviceUnmountPolicy: %v", err)
				return false
			}
		}

		if testDenyInvalidContainerCreation {
			err = policy.WithMetadataRollback(func() error {
				_, _, _, policyErr = policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
				return policyErr
			})
			if policyErr == nil {
				t.Errorf("EnforceCreateContainerPolicy should have failed due to missing (reverted) overlay mount")
				return false
			}
		}

		if newContainerID {
			tc.containerID = testDataGenerator.uniqueContainerID()
		}

		err = mountImageForContainerWithID(policy, container, tc.containerID)
		if err != nil {
			t.Errorf("Failed to mount image for container after reverting and retrying: %v", err)
			return false
		}
		_, _, _, err = policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
		if err != nil {
			t.Errorf("Failed to EnforceCreateContainerPolicy after retrying: %v", err)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceCreateContainerPolicy_RejectRevertedOverlayMount: %v", err)
	}
}

func Test_Rego_ExecInContainerPolicy_RequiredEnvMissingHasErrorMessage(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	container := selectContainerFromContainerList(constraints.containers, testRand)
	neededEnv := generateRandomEnvironmentVariable(testRand)
	requiredRule := EnvRuleConfig{
		Strategy: "string",
		Rule:     neededEnv,
		Required: true,
	}

	container.EnvRules = append(container.EnvRules, requiredRule)

	tc, err := setupRegoRunningContainerTest(constraints, false)
	if err != nil {
		t.Fatal(err)
	}

	running := selectContainerFromRunningContainers(tc.runningContainers, testRand)

	process := selectExecProcess(running.container.ExecProcesses, testRand)

	allEnvs := buildEnvironmentVariablesFromEnvRules(running.container.EnvRules, testRand)
	envList := make([]string, 0, len(container.EnvRules))
	for _, env := range allEnvs {
		if env != requiredRule.Rule {
			envList = append(envList, env)
		}
	}
	user := buildIDNameFromConfig(running.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(running.container.User, testRand)
	umask := running.container.User.Umask
	capabilities := running.container.Capabilities.toExternal()

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(constraints.ctx, running.containerID, process.Command, envList, running.container.WorkingDir, running.container.NoNewPrivileges, user, groups, umask, &capabilities)

	// not getting an error means something is broken
	if err == nil {
		t.Fatal("Unexpected success when enforcing policy")
	}

	if !assertDecisionJSONContains(t, err, "missing required environment variable") {
		fmt.Print(err.Error())
		t.Fatal("No error message given for missing required environment variable")
	}
}

func Test_Rego_ExecExternalProcessPolicy_RequiredEnvMissingHasErrorMessage(t *testing.T) {
	constraints := generateConstraints(testRand, 1)
	process := generateExternalProcess(testRand)
	neededEnv := generateRandomEnvironmentVariable(testRand)
	requiredRule := EnvRuleConfig{
		Strategy: "string",
		Rule:     neededEnv,
		Required: true,
	}

	process.envRules = append(process.envRules, requiredRule)

	constraints.externalProcesses = append(constraints.externalProcesses, process)
	securityPolicy := constraints.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	policy, err := newRegoPolicy(securityPolicy.marshalRego(),
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts),
		testOSType)
	if err != nil {
		t.Fatal(err)
	}

	allEnvs := buildEnvironmentVariablesFromEnvRules(process.envRules, testRand)
	envList := make([]string, 0, len(process.envRules))
	for _, env := range allEnvs {
		if env != requiredRule.Rule {
			envList = append(envList, env)
		}
	}

	_, _, err = policy.EnforceExecExternalProcessPolicy(constraints.ctx, process.command, envList, process.workingDir)
	if err == nil {
		t.Fatal("Policy was unexpectedly not enforced")
	}

	if !assertDecisionJSONContains(t, err, "missing required environment variable") {
		fmt.Print(err.Error())
		t.Fatal("No error message given for missing required environment variable")
	}
}

func Test_Rego_EnforceContainerNoNewPrivilegesPolicy_FalseAllowsFalse(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = false

	tc, err := setupSimpleRegoCreateContainerTest(p)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, false, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	if err != nil {
		t.Fatal("Unexpected failure with false")
	}
}

func Test_Rego_EnforceContainerNoNewPrivilegesPolicy_FalseAllowsTrue(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = false

	tc, err := setupSimpleRegoCreateContainerTest(p)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, true, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	if err != nil {
		t.Fatal("Unexpected failure with true")
	}
}

func Test_Rego_EnforceContainerNoNewPrivilegesPolicy_TrueDisallowsFalse(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = true

	tc, err := setupSimpleRegoCreateContainerTest(p)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, false, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	if err == nil {
		t.Fatal("Unexpected success with false")
	}

	if !assertDecisionJSONContains(t, err, "invalid noNewPrivileges") {
		t.Fatal("Expected error message is missing")
	}
}

func Test_Rego_EnforceContainerNoNewPrivilegesPolicy_TrueAllowsTrue(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = true

	tc, err := setupSimpleRegoCreateContainerTest(p)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, true, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	if err != nil {
		t.Fatal("Unexpected failure with true")
	}
}

func Test_Rego_EnforceExecInContainerNoNewPrivilegesPolicy_FalseAllowsFalse(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = false

	tc, err := setupRegoRunningContainerTest(p, false)
	if err != nil {
		t.Fatal(err)
	}

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask
	capabilities := container.container.Capabilities.toExternal()

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, false, user, groups, umask, &capabilities)

	if err != nil {
		t.Fatal("Unexpected failure with false")
	}
}

func Test_Rego_EnforceExecInContainerNoNewPrivilegesPolicy_FalseAllowsTrue(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = false

	tc, err := setupRegoRunningContainerTest(p, false)
	if err != nil {
		t.Fatal(err)
	}

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask
	capabilities := container.container.Capabilities.toExternal()

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, true, user, groups, umask, &capabilities)

	if err != nil {
		t.Fatal("Unexpected failure with true")
	}
}

func Test_Rego_EnforceExecInContainerNoNewPrivilegesPolicy_TrueDisallowsFalse(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = true

	tc, err := setupRegoRunningContainerTest(p, false)
	if err != nil {
		t.Fatal(err)
	}

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask
	capabilities := container.container.Capabilities.toExternal()

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, false, user, groups, umask, &capabilities)

	if err == nil {
		t.Fatal("Unexpected success with false")
	}

	if !assertDecisionJSONContains(t, err, "invalid noNewPrivileges") {
		t.Fatal("Expected error message is missing")
	}
}

func Test_Rego_EnforceExecInContainerNoNewPrivilegesPolicy_TrueAllowsTrue(t *testing.T) {
	p := generateConstraints(testRand, 1)
	p.containers[0].NoNewPrivileges = true

	tc, err := setupRegoRunningContainerTest(p, false)
	if err != nil {
		t.Fatal(err)
	}

	container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
	process := selectExecProcess(container.container.ExecProcesses, testRand)
	envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
	user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
	groups := buildGroupIDNamesFromUser(container.container.User, testRand)
	umask := container.container.User.Umask
	capabilities := container.container.Capabilities.toExternal()

	_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, true, user, groups, umask, &capabilities)

	if err != nil {
		t.Fatal("Unexpected failure with true")
	}
}

func Test_Rego_EnforceContainerUserPolicy_UserName_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		user := generateIDName(testRand)

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid user")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceContainerUserPolicy_UserName_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceContainerUserPolicy_GroupNames_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		groups := append(tc.groups, generateIDName(testRand))

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, groups, tc.umask, tc.capabilities, tc.seccomp)

		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid user")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceContainerUserPolicy_GroupNames_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceContainerUserPolicy_Umask_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		umask := "0888"

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(p.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, umask, tc.capabilities, tc.seccomp)

		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid user")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceContainerUserPolicy_Umask_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceExecInContainerUserPolicy_Username_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask
		capabilities := container.container.Capabilities.toExternal()

		user := generateIDName(testRand)

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid user")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 10, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceExecInContainerUserPolicy_Username_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceExecInContainerUserPolicy_GroupNames_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		umask := container.container.User.Umask
		capabilities := container.container.Capabilities.toExternal()

		groups = append(groups, generateIDName(testRand))

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid user")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 10, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceExecInContainerUserPolicy_GroupNames_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceExecInContainerUserPolicy_Umask_NoMatches(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupRegoRunningContainerTest(p, false)
		if err != nil {
			t.Error(err)
			return false
		}

		container := selectContainerFromRunningContainers(tc.runningContainers, testRand)
		process := selectExecProcess(container.container.ExecProcesses, testRand)
		envList := buildEnvironmentVariablesFromEnvRules(container.container.EnvRules, testRand)
		user := buildIDNameFromConfig(container.container.User.UserIDName, testRand)
		groups := buildGroupIDNamesFromUser(container.container.User, testRand)
		capabilities := container.container.Capabilities.toExternal()

		// This value will never be generated by our generators as it isn't valid.
		// We don't care about valid for this test, only that it won't match any
		// generated value.
		umask := "8888"

		_, _, _, err = tc.policy.EnforceExecInContainerPolicy(p.ctx, container.containerID, process.Command, envList, container.container.WorkingDir, container.container.NoNewPrivileges, user, groups, umask, &capabilities)

		// not getting an error means something is broken
		if err == nil {
			return false
		}

		return assertDecisionJSONContains(t, err, "invalid user")
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 10, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceExecInContainerUserPolicy_Umask_NoMatches: %v", err)
	}
}

func Test_Rego_EnforceCreateContainerUserPolicy_UserIDName_Re2Match(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].User.UserIDName = IDNameConfig{
		Strategy: IDNameStrategyRegex,
		Rule:     "foo\\d+",
	}

	tc, err := setupSimpleRegoCreateContainerTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	user := IDName{
		ID:   "1000",
		Name: "foo123",
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
	if err != nil {
		t.Errorf("Expected container setup to be allowed. It wasn't: %v", err)
	}
}

func Test_Rego_EnforceCreateContainerUserPolicy_UserIDName_AnyMatch(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].User.UserIDName = IDNameConfig{
		Strategy: IDNameStrategyAny,
		Rule:     "",
	}

	tc, err := setupSimpleRegoCreateContainerTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	user := generateIDName(testRand)

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
	if err != nil {
		t.Errorf("Expected container setup to be allowed. It wasn't: %v", err)
	}
}

func Test_Rego_EnforceCreateContainerUserPolicy_GroupIDName_Re2Match(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].User.GroupIDNames = append(gc.containers[0].User.GroupIDNames, IDNameConfig{
		Strategy: IDNameStrategyRegex,
		Rule:     "foo\\d+",
	})

	tc, err := setupSimpleRegoCreateContainerTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	groups := append(tc.groups, IDName{ID: "1000", Name: "foo123"})

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, groups, tc.umask, tc.capabilities, tc.seccomp)
	if err != nil {
		t.Errorf("Expected container setup to be allowed. It wasn't: %v", err)
	}
}

func Test_Rego_EnforceCreateContainerUserPolicy_GroupIDName_AnyMatch(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].User.GroupIDNames = append(gc.containers[0].User.GroupIDNames, IDNameConfig{
		Strategy: IDNameStrategyAny,
		Rule:     "",
	})

	tc, err := setupSimpleRegoCreateContainerTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	groups := append(tc.groups, generateIDName(testRand))

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, groups, tc.umask, tc.capabilities, tc.seccomp)
	if err != nil {
		t.Errorf("Expected container setup to be allowed. It wasn't: %v", err)
	}
}

func Test_Rego_EnforceCreateContainerSeccompPolicy_NoMatch(t *testing.T) {
	gc := generateConstraints(testRand, 1)

	tc, err := setupSimpleRegoCreateContainerTest(gc)
	if err != nil {
		t.Fatalf("unable to setup test: %v", err)
	}

	seccomp := generateRootHash(testRand)

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, seccomp)
	if err == nil {
		t.Error("Expected container setup to not be allowed.")
	} else if !assertDecisionJSONContains(t, err, "invalid seccomp") {
		t.Error("`invalid seccomp` missing from error message")
	}
}

func Test_Rego_FrameworkSVN(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	securityPolicy := gc.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	code := securityPolicy.marshalRego()
	code = strings.Replace(code, "framework_version", "framework_svn", 1)

	policy, err := newRegoPolicy(code,
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts),
		testOSType)
	if err != nil {
		t.Fatalf("unable to create policy: %v", err)
	}

	value, err := policy.rego.RawQuery("data.framework.policy_framework_version", map[string]interface{}{})
	if err != nil {
		t.Fatalf("unable to query policy: %v", err)
	}

	policyFrameworkVersion, ok := value[0].Expressions[0].Value.(string)
	if ok {
		if policyFrameworkVersion != frameworkVersion {
			t.Error("policy_framework_version is not set correctly from framework_svn")
		}
	} else {
		t.Error("no result set from querying data.framework.policy_framework_version")
	}
}

func Test_Rego_Fragment_FrameworkSVN(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.fragments = generateFragments(testRand, 1)

	gc.fragments = generateFragments(testRand, 1)
	gc.fragments[0].minimumSVN = generateSemver(testRand)
	securityPolicy := gc.toPolicy()

	defaultMounts := toOCIMounts(generateMounts(testRand))
	privilegedMounts := toOCIMounts(generateMounts(testRand))
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), defaultMounts, privilegedMounts, testOSType)

	if err != nil {
		t.Fatalf("error compiling policy: %v", err)
	}

	fragmentConstraints := generateConstraints(testRand, 1)
	fragmentConstraints.svn = mustIncrementSVN(gc.fragments[0].minimumSVN)
	code := fragmentConstraints.toFragment().marshalRego()

	// Simulate what the actual fragment loading code does.  We need to add this
	// definition even if there are no arguments and the main fragment code does
	// not use the parameter functions, otherwise it will fail Rego compilation
	// with unsafe variable error.
	code, err = getRegoWithParameterDefinitions(code, make(map[string]interface{}))
	if err != nil {
		t.Fatalf("Error adding parameter definitions to fragment rego: %v", err)
	}

	policy.rego.AddModule(fragmentConstraints.namespace, &rpi.RegoModule{
		Namespace: fragmentConstraints.namespace,
		Feed:      gc.fragments[0].feed,
		Issuer:    gc.fragments[0].issuer,
		Code:      code,
	})

	input := map[string]interface{}{
		"namespace": fragmentConstraints.namespace,
	}
	result, err := policy.rego.RawQuery("data.framework.fragment_framework_version", input)

	if err != nil {
		t.Fatalf("error querying policy: %v", err)
	}

	fragmentFrameworkVersion, ok := result[0].Expressions[0].Value.(string)

	if ok {
		if fragmentFrameworkVersion != frameworkVersion {
			t.Error("fragment_framework_version is not set correctly from framework_svn")
		}
	} else {
		t.Error("no result set from querying data.framework.fragment_framework_version")
	}
}

func Test_Rego_APISVN(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	securityPolicy := gc.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	code := securityPolicy.marshalRego()
	code = strings.Replace(code, "api_version", "api_svn", 1)

	policy, err := newRegoPolicy(code,
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts),
		testOSType)
	if err != nil {
		t.Fatalf("unable to create policy: %v", err)
	}

	value, err := policy.rego.RawQuery("data.framework.policy_api_version", map[string]interface{}{})
	if err != nil {
		t.Fatalf("unable to query policy: %v", err)
	}

	policyAPIVersion, ok := value[0].Expressions[0].Value.(string)
	if ok {
		if policyAPIVersion != apiVersion {
			t.Error("policy_api_version is not set correctly from api_svn")
		}
	} else {
		t.Error("no result set from querying data.framework.policy_api_version")
	}
}

func Test_Rego_NoReason(t *testing.T) {
	code := `package policy

	api_version := "0.6.0"

	mount_device := {"allowed": false}
`
	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create policy: %v", err)
	}

	ctx := context.Background()
	err = policy.EnforceDeviceMountPolicy(ctx, generateMountTarget(testRand), generateRootHash(testRand))
	if err == nil {
		t.Error("expected error, got nil")
	}

	assertDecisionJSONContains(t, err, noReasonMessage)
}

func Test_Rego_ErrorTruncation(t *testing.T) {
	f := func(p *generatedConstraints) bool {
		tc, err := setupSimpleRegoCreateContainerTest(p)
		if err != nil {
			t.Error(err)
			return false
		}

		maxErrorMessageLength := int(randMinMax(testRand, 128, 4*1024))
		tc.policy.maxErrorMessageLength = maxErrorMessageLength

		_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, randString(testRand, 20), tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)
		// not getting an error means something is broken
		if err == nil {
			return false
		}

		if len(err.Error()) > maxErrorMessageLength {
			return assertDecisionJSONContains(t, err, `"reason.error_objects","input","reason"`)
		}

		policyDecisionJSON, err := ExtractPolicyDecision(err.Error())
		if err != nil {
			t.Errorf("unable to extract policy decision JSON: %v", err)
			return false
		}

		var policyDecision map[string]interface{}
		err = json.Unmarshal([]byte(policyDecisionJSON), &policyDecision)
		if err != nil {
			t.Errorf("unable to unmarshal policy decision: %v", err)
		}

		if truncated, ok := policyDecision["truncated"].([]interface{}); ok {
			if truncated[0].(string) != "reason.error_objects" {
				t.Error("first item to be truncated should be reason.error_objects")
				return false
			} else if len(truncated) > 1 && truncated[1].(string) != "input" {
				t.Error("second item to be truncated should be input")
				return false
			}
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 50, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_EnforceOverlayMountPolicy_No_Matches failed: %v", err)
	}
}

func Test_Rego_ErrorTruncation_Unable(t *testing.T) {
	gc := generateConstraints(testRand, maxContainersInGeneratedConstraints)
	tc, err := setupRegoOverlayTest(gc, false)
	if err != nil {
		t.Fatal(err)
	}

	maxErrorMessageLength := 32
	tc.policy.maxErrorMessageLength = maxErrorMessageLength
	err = tc.policy.EnforceOverlayMountPolicy(
		gc.ctx, tc.containerID, tc.layers, getOverlayMountTarget(tc.containerID))

	if err == nil {
		t.Fatal("Policy did not throw the expected error")
	}

	assertDecisionJSONContains(t, err, `"reason.error_objects","input","reason"`)
}

func Test_Rego_ErrorTruncation_CustomPolicy(t *testing.T) {
	code := fmt.Sprintf(`package policy

	api_version := "0.6.0"

	mount_device := {"allowed": false}

	reason := {"custom_error": "%s"}
`, randString(testRand, 2048))

	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create policy: %v", err)
	}

	policy.maxErrorMessageLength = 512
	ctx := context.Background()
	err = policy.EnforceDeviceMountPolicy(ctx, generateMountTarget(testRand), generateRootHash(testRand))
	if err == nil {
		t.Error("expected error, got nil")
	}

	assertDecisionJSONContains(t, err, `"input","reason"`)
}

func Test_Rego_Missing_Enforcement_Point(t *testing.T) {
	code := `package policy

	api_svn := "0.10.0"

	mount_device := {"allowed": true}
	unmount_device := {"allowed": true}
	mount_overlay := {"allowed": true}
	unmount_overlay := {"allowed": true}

	reason := {"errors": data.framework.errors}
`

	policy, err := newRegoPolicy(code, []oci.Mount{}, []oci.Mount{}, testOSType)

	if err != nil {
		t.Fatalf("unable to create policy: %v", err)
	}

	sandboxID := generateSandboxID(testRand)
	containerID := generateContainerID(testRand)
	argList := generateCommand(testRand)
	envList := generateEnvironmentVariables(testRand)
	workingDir := generateWorkingDir(testRand)
	mounts := []oci.Mount{}
	user := generateIDName(testRand)
	groups := []IDName{}
	umask := generateUmask(testRand)
	capabilities := &oci.LinuxCapabilities{
		Bounding:    DefaultUnprivilegedCapabilities(),
		Effective:   DefaultUnprivilegedCapabilities(),
		Inheritable: EmptyCapabiltiesSet(),
		Permitted:   DefaultUnprivilegedCapabilities(),
		Ambient:     EmptyCapabiltiesSet(),
	}

	ctx := context.Background()
	_, _, _, err = policy.EnforceCreateContainerPolicy(
		ctx,
		sandboxID,
		containerID,
		argList,
		envList,
		workingDir,
		mounts,
		false,
		false,
		user,
		groups,
		umask,
		capabilities,
		"",
	)

	assertDecisionJSONContains(t, err, "rule for create_container is missing from policy")
}

func Test_Rego_Capabiltiies_Placeholder_Object_Privileged(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].Capabilities = &capabilitiesInternal{
		Bounding:    DefaultPrivilegedCapabilities(),
		Effective:   DefaultPrivilegedCapabilities(),
		Inheritable: DefaultPrivilegedCapabilities(),
		Permitted:   DefaultPrivilegedCapabilities(),
		Ambient:     EmptyCapabiltiesSet(),
	}
	tc, err := setupSimpleRegoCreateContainerTest(gc)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, randString(testRand, 20), tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	if err == nil {
		t.Fatal("Policy did not throw the expected error")
	}

	assertDecisionJSONContains(t, err, "[privileged]")
	assertDecisionJSONDoesNotContain(t, err, DefaultPrivilegedCapabilities()...)
}

func Test_Rego_Capabiltiies_Placeholder_Object_Unprivileged(t *testing.T) {
	gc := generateConstraints(testRand, 1)
	gc.containers[0].Capabilities = &capabilitiesInternal{
		Bounding:    DefaultUnprivilegedCapabilities(),
		Effective:   DefaultUnprivilegedCapabilities(),
		Inheritable: EmptyCapabiltiesSet(),
		Permitted:   DefaultUnprivilegedCapabilities(),
		Ambient:     EmptyCapabiltiesSet(),
	}
	tc, err := setupSimpleRegoCreateContainerTest(gc)
	if err != nil {
		t.Fatal(err)
	}

	_, _, _, err = tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, randString(testRand, 20), tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	if err == nil {
		t.Fatal("Policy did not throw the expected error")
	}

	assertDecisionJSONContains(t, err, "[unprivileged]")
	assertDecisionJSONDoesNotContain(t, err, DefaultUnprivilegedCapabilities()...)
}

func Test_Rego_GetUserInfo_WithEtcPasswdAndGroup(t *testing.T) {
	etcPasswdString := strings.Join([]string{
		"root:x:0:0:root:/root:/bin/bash",
		"daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin",
		"postgres:x:105:111:PostgreSQL administrator,,,:/var/lib/postgresql:/bin/bash",
		"ihavenogroup:x:1000:1000:ihavenogroup:/home/ihavenogroup:/bin/bash",
		"nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin",
		"",
	}, "\n")
	etcGroupsString := strings.Join([]string{
		"root:x:0:",
		"daemon:x:1:",
		"postgres:x:111:",
		"nogroup:x:65534:",
		"",
	}, "\n")

	testDir := t.TempDir()
	os.MkdirAll(filepath.Join(testDir, "etc"), 0755)
	if err := os.WriteFile(filepath.Join(testDir, "etc/passwd"), []byte(etcPasswdString), 0644); err != nil {
		t.Fatalf("Failed to write /etc/passwd: %v", err)
	}
	if err := os.WriteFile(filepath.Join(testDir, "etc/group"), []byte(etcGroupsString), 0644); err != nil {
		t.Fatalf("Failed to write /etc/group: %v", err)
	}

	regoEnforcer, err := newRegoPolicy(openDoorRego, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot compile open door rego policy: %v", err)
		return
	}

	testCases := []getUserInfoTestCase{
		{
			userStrs:           []string{"0:0", "root:root", "0:root", "root:0", "root", "0", ""},
			additionalGIDs:     []uint32{},
			expectedUID:        0,
			expectedGIDs:       []int{0},
			expectedUsername:   "root",
			expectedGroupNames: []string{"root"},
		},
		{
			userStrs:           []string{"1:1", "daemon:daemon", "1:daemon", "daemon:1", "daemon", "1"},
			additionalGIDs:     []uint32{},
			expectedUID:        1,
			expectedGIDs:       []int{1},
			expectedUsername:   "daemon",
			expectedGroupNames: []string{"daemon"},
		},
		{
			userStrs:           []string{"1:0", "daemon:root", "daemon:0", "1:root"},
			additionalGIDs:     []uint32{},
			expectedUID:        1,
			expectedGIDs:       []int{0},
			expectedUsername:   "daemon",
			expectedGroupNames: []string{"root"},
		},
		{
			userStrs:           []string{"105:111", "postgres:postgres", "105", "postgres", "105:postgres", "postgres:111"},
			additionalGIDs:     []uint32{},
			expectedUID:        105,
			expectedGIDs:       []int{111},
			expectedUsername:   "postgres",
			expectedGroupNames: []string{"postgres"},
		},
		{
			userStrs:           []string{"postgres:daemon", "105:1", "postgres:1", "105:daemon"},
			additionalGIDs:     []uint32{},
			expectedUID:        105,
			expectedGIDs:       []int{1},
			expectedUsername:   "postgres",
			expectedGroupNames: []string{"daemon"},
		},
		{
			userStrs:           []string{"1234", "1234:0"},
			additionalGIDs:     []uint32{},
			expectedUID:        1234,
			expectedGIDs:       []int{0},
			expectedUsername:   "",
			expectedGroupNames: []string{"root"},
		},
		{
			userStrs:           []string{"0:1234"},
			additionalGIDs:     []uint32{},
			expectedUID:        0,
			expectedGIDs:       []int{1234},
			expectedUsername:   "root",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:           []string{"1234:1234"},
			additionalGIDs:     []uint32{},
			expectedUID:        1234,
			expectedGIDs:       []int{1234},
			expectedUsername:   "",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:           []string{"1234:postgres", "1234:111"},
			additionalGIDs:     []uint32{},
			expectedUID:        1234,
			expectedGIDs:       []int{111},
			expectedUsername:   "",
			expectedGroupNames: []string{"postgres"},
		},
		{
			userStrs:           []string{"postgres:1234", "105:1234"},
			additionalGIDs:     []uint32{},
			expectedUID:        105,
			expectedGIDs:       []int{1234},
			expectedUsername:   "postgres",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:           []string{"ihavenogroup:nogroup", "ihavenogroup:65534", "1000:65534"},
			additionalGIDs:     []uint32{},
			expectedUID:        1000,
			expectedGIDs:       []int{65534},
			expectedUsername:   "ihavenogroup",
			expectedGroupNames: []string{"nogroup"},
		},
		{
			userStrs:           []string{"ihavenogroup", "ihavenogroup:1000", "1000:1000"},
			additionalGIDs:     []uint32{},
			expectedUID:        1000,
			expectedGIDs:       []int{1000},
			expectedUsername:   "ihavenogroup",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:       []string{"nobody", "nobody:nogroup", "nobody:65534", "65534:65534", "65534:nogroup"},
			additionalGIDs: []uint32{100},
			expectErr:      true, // non-existent additionalGIDs not allowed
		},
		{
			userStrs:           []string{"nobody", "nobody:nogroup", "nobody:65534", "65534:65534", "65534:nogroup"},
			additionalGIDs:     []uint32{111},
			expectedUID:        65534,
			expectedGIDs:       []int{65534, 111},
			expectedUsername:   "nobody",
			expectedGroupNames: []string{"nogroup", "postgres"},
		},
		{
			userStrs:           []string{"1234", "1234:0"},
			additionalGIDs:     []uint32{111},
			expectedUID:        1234,
			expectedGIDs:       []int{0, 111},
			expectedUsername:   "",
			expectedGroupNames: []string{"root", "postgres"},
		},
		{
			userStrs:       []string{"nonexistentuser", "nonexistentuser:0", "nonexistentuser:nonexistentgroup"},
			additionalGIDs: []uint32{},
			expectErr:      true, // non-existent username will fail since we don't know the UID
		},
		{
			userStrs:       []string{"postgres:nonexistentgroup", "105:nonexistentgroup"},
			additionalGIDs: []uint32{},
			expectErr:      true, // non-existent group will fail since we don't know the GID
		},
		{
			userStrs:       []string{":", "malformed:b:c", ":root", "root:", ":0", "0:", "2a01:110::/32"},
			additionalGIDs: []uint32{},
			expectErr:      true,
		},
	}

	for i, tc := range testCases {
		t.Run(fmt.Sprintf("TestCase%d", i), func(t *testing.T) {
			for _, userStr := range tc.userStrs {
				testGetUserInfo(t, tc, userStr, regoEnforcer, testDir)
			}
		})
	}
}

func Test_Rego_GetUserInfo_NoEtc(t *testing.T) {
	testDir := t.TempDir()

	regoEnforcer, err := newRegoPolicy(openDoorRego, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot compile open door rego policy: %v", err)
		return
	}

	testCases := []getUserInfoTestCase{
		{
			userStrs:           []string{"0:0", "0", ""},
			additionalGIDs:     []uint32{},
			expectedUID:        0,
			expectedGIDs:       []int{0},
			expectedUsername:   "",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:           []string{"1:1"},
			additionalGIDs:     []uint32{},
			expectedUID:        1,
			expectedGIDs:       []int{1},
			expectedUsername:   "",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:       []string{"root:root", "root", "daemon:daemon", "1:daemon", "daemon:1", "daemon", "daemon:root", "daemon:0"},
			additionalGIDs: []uint32{},
			expectErr:      true, // no /etc/passwd or /etc/group, so we cannot resolve any names
		},
		{
			userStrs:           []string{"1:0", "1"},
			additionalGIDs:     []uint32{},
			expectedUID:        1,
			expectedGIDs:       []int{0},
			expectedUsername:   "",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:           []string{"1234:4321"},
			additionalGIDs:     []uint32{},
			expectedUID:        1234,
			expectedGIDs:       []int{4321},
			expectedUsername:   "",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:       []string{"1234:4321"},
			additionalGIDs: []uint32{5678, 9012},
			expectErr:      true, // non-existent additionalGIDs not allowed
		},
		{
			userStrs:       []string{":", "malformed:b:c", ":root", "root:", ":0", "0:", "2a01:110::/32"},
			additionalGIDs: []uint32{},
			expectErr:      true,
		},
	}

	for i, tc := range testCases {
		t.Run(fmt.Sprintf("TestCase%d", i), func(t *testing.T) {
			for _, userStr := range tc.userStrs {
				testGetUserInfo(t, tc, userStr, regoEnforcer, testDir)
			}
		})
	}
}

func Test_Rego_GetUserInfo_EtcPasswdOnly(t *testing.T) {
	etcPasswdString := strings.Join([]string{
		"root:x:0:0:root:/root:/bin/bash",
		"daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin",
		"postgres:x:105:111:PostgreSQL administrator,,,:/var/lib/postgresql:/bin/bash",
		"ihavenogroup:x:1000:1000:ihavenogroup:/home/ihavenogroup:/bin/bash",
		"nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin",
		"",
	}, "\n")

	testDir := t.TempDir()
	os.MkdirAll(filepath.Join(testDir, "etc"), 0755)
	if err := os.WriteFile(filepath.Join(testDir, "etc/passwd"), []byte(etcPasswdString), 0644); err != nil {
		t.Fatalf("Failed to write /etc/passwd: %v", err)
	}

	regoEnforcer, err := newRegoPolicy(openDoorRego, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Errorf("cannot compile open door rego policy: %v", err)
		return
	}

	testCases := []getUserInfoTestCase{
		{
			userStrs:           []string{"0:0", "root:0", "0", "root", ""},
			additionalGIDs:     []uint32{},
			expectedUID:        0,
			expectedGIDs:       []int{0},
			expectedUsername:   "root",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:           []string{"1000:1234", "ihavenogroup:1234"},
			additionalGIDs:     []uint32{},
			expectedUID:        1000,
			expectedGIDs:       []int{1234},
			expectedUsername:   "ihavenogroup",
			expectedGroupNames: []string{""},
		},
		{
			userStrs:       []string{"nonexistentuser"},
			additionalGIDs: []uint32{},
			expectErr:      true, // non-existent username will fail since we don't know the UID
		},
		{
			userStrs:       []string{"1000:root", "0:root"},
			additionalGIDs: []uint32{},
			expectErr:      true, // No /etc/group, can't resolve group names
		},
		{
			userStrs:           []string{"1234"},
			additionalGIDs:     []uint32{},
			expectedUID:        1234,
			expectedGIDs:       []int{0},
			expectedUsername:   "",
			expectedGroupNames: []string{""},
		},
	}

	for i, tc := range testCases {
		t.Run(fmt.Sprintf("TestCase%d", i), func(t *testing.T) {
			for _, userStr := range tc.userStrs {
				testGetUserInfo(t, tc, userStr, regoEnforcer, testDir)
			}
		})
	}
}

// Test platform rules in fragment, container in main policy
func Test_Rego_PlatformRules_InFragment1(t *testing.T) {
	f := func(gc *generatedConstraints, skipLoadFragment bool, fragmentDontIncludePlatformRules bool) bool {
		platformFragment := fragment{
			issuer:     testDataGenerator.uniqueFragmentIssuer(),
			feed:       "infra",
			minimumSVN: "1",
			includes: []string{
				"platform_rules",
			},
		}

		if fragmentDontIncludePlatformRules {
			platformFragment.includes = []string{
				"containers",
			}
		}

		gc.fragments = []*fragment{&platformFragment}

		securityPolicy := gc.toPolicy()
		defaultMounts := generateMounts(testRand)
		privilegedMounts := generateMounts(testRand)

		policy, err := newRegoPolicy(securityPolicy.marshalRego(),
			toOCIMounts(defaultMounts),
			toOCIMounts(privilegedMounts), testOSType)
		if err != nil {
			t.Fatalf("failed to create rego policy: %v", err)
		}

		if !skipLoadFragment {
			err = policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: platformFragment.issuer, Feed: platformFragment.feed, Rego: platformRulesFragmentPolicyCode})
			if err != nil {
				t.Fatalf("failed to load infra fragment: %v", err)
			}
		}

		container := selectContainerFromContainerList(gc.containers, testRand)
		containerID, err := mountImageForContainer(policy, container)
		if err != nil {
			t.Errorf("failed to mount image for container: %v", err)
			return false
		}

		tc, err := createTestContainerSpec(gc, containerID, container, false, policy, defaultMounts, privilegedMounts)
		if err != nil {
			t.Fatalf("failed to create test container spec: %v", err)
		}
		tc.envList = append(tc.envList, "Fabric_NodeIPOrFqdn=10.0.0.1")
		tc.mounts = append(tc.mounts, oci.Mount{
			Source:      fmt.Sprintf("/run/gcs/c/%s/sandboxMounts/tmp/atlas/emptydir/serviceaccount", tc.sandboxID),
			Destination: "/var/run/secrets/kubernetes.io/serviceaccount",
			Type:        "bind",
			Options:     []string{"rbind", "rshared", "ro"},
		})

		envsToKeep, _, _, err := tc.policy.EnforceCreateContainerPolicy(gc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

		if skipLoadFragment || fragmentDontIncludePlatformRules {
			if err == nil {
				t.Error("expected error due to missing platform rules, got nil")
				return false
			}
			assertDecisionJSONContains(t, err, "invalid env list: Fabric_NodeIPOrFqdn")
			assertDecisionJSONContains(t, err, "invalid mount list: /var/run/secrets/kubernetes.io/serviceaccount")
			return true
		}

		// getting an error means something is broken
		if err != nil {
			t.Error(err)
			return false
		}

		slices.Sort(tc.envList)
		slices.Sort(envsToKeep)
		if !slices.Equal(tc.envList, envsToKeep) {
			t.Errorf("expected envs to keep = %v, got %v", tc.envList, envsToKeep)
			return false
		}

		return true
	}

	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_PlatformRules_InFragment1 failed: %v", err)
	}
}

// Test platform rule and container both in separate fragment
func Test_Rego_PlatformRules_InFragment2(t *testing.T) {
	f := func(gc *generatedConstraints, loadPlatformRulesFragmentFirst bool, skipLoadPlatformRulesFragment bool) bool {
		// Generate some random fragments in the policy
		gc.fragments = generateFragments(testRand, maxFragmentsInGeneratedConstraints)
		// Pick one or two to use for container create test
		containerFragments := selectFragmentsFromConstraints(gc, testRand.Intn(2)+1, []string{"containers"}, []string{}, false, frameworkVersion, false)
		// Now add platform rules fragment in a random position
		platformFragment := fragment{
			issuer:     testDataGenerator.uniqueFragmentIssuer(),
			feed:       "infra",
			minimumSVN: "1",
			includes: []string{
				"platform_rules",
			},
		}
		gc.fragments = append(gc.fragments, &platformFragment)
		testRand.Shuffle(len(gc.fragments), func(i, j int) {
			gc.fragments[i], gc.fragments[j] = gc.fragments[j], gc.fragments[i]
		})

		containers := make([]*regoFragmentContainer, len(containerFragments))

		// c.f. setupRegoFragmentTestConfig
		for i, fragment := range containerFragments {
			containers[i] = makeContainerFromGeneratedFragment(fragment)

			containers[i].envList = append(containers[i].envList, "Fabric_NodeIPOrFqdn=10.0.0.1")
			containers[i].mounts = append(containers[i].mounts, oci.Mount{
				Source:      fmt.Sprintf("/run/gcs/c/%s/sandboxMounts/tmp/atlas/emptydir/serviceaccount", containers[i].sandboxID),
				Destination: "/var/run/secrets/kubernetes.io/serviceaccount",
				Type:        "bind",
				Options:     []string{"rbind", "rshared", "ro"},
			})

			code := fragment.constraints.toFragment().marshalRego()
			fragment.code = setFrameworkVersion(code, frameworkVersion)
		}

		securityPolicy := gc.toPolicy()
		defaultMounts := generateMounts(testRand)
		privilegedMounts := generateMounts(testRand)

		policy, err := newRegoPolicy(securityPolicy.marshalRego(),
			toOCIMounts(defaultMounts),
			toOCIMounts(privilegedMounts), testOSType)
		if err != nil {
			t.Fatalf("failed to create rego policy: %v", err)
		}

		if loadPlatformRulesFragmentFirst {
			if !skipLoadPlatformRulesFragment {
				err = policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: platformFragment.issuer, Feed: platformFragment.feed, Rego: platformRulesFragmentPolicyCode})
				if err != nil {
					t.Fatalf("failed to load platform rules fragment: %v", err)
				}
			}
			for _, containerFragment := range containerFragments {
				err = policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: containerFragment.info.issuer, Feed: containerFragment.info.feed, Rego: containerFragment.code})
				if err != nil {
					t.Fatalf("failed to load container fragment: %v", err)
				}
			}
		} else {
			for _, containerFragment := range containerFragments {
				err = policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: containerFragment.info.issuer, Feed: containerFragment.info.feed, Rego: containerFragment.code})
				if err != nil {
					t.Fatalf("failed to load container fragment: %v", err)
				}
			}
			if !skipLoadPlatformRulesFragment {
				err = policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: platformFragment.issuer, Feed: platformFragment.feed, Rego: platformRulesFragmentPolicyCode})
				if err != nil {
					t.Fatalf("failed to load platform rules fragment: %v", err)
				}
			}
		}

		for _, container := range containers {
			containerID, err := mountImageForContainer(policy, container.container)
			if err != nil {
				t.Errorf("failed to mount image for container: %v", err)
				return false
			}

			_, _, _, err = policy.EnforceCreateContainerPolicy(gc.ctx,
				container.sandboxID,
				containerID,
				copyStrings(container.container.Command),
				copyStrings(container.envList),
				container.container.WorkingDir,
				copyMounts(container.mounts),
				false,
				container.container.NoNewPrivileges,
				container.user,
				container.groups,
				container.container.User.Umask,
				container.capabilities,
				container.seccomp,
			)

			if !skipLoadPlatformRulesFragment {
				if err != nil {
					t.Errorf("unable to create container from fragment: %v", err)
					return false
				}
			} else {
				if err == nil {
					t.Error("expected error due to missing platform rules, got nil")
					return false
				}
				assertDecisionJSONContains(t, err, "invalid env list: Fabric_NodeIPOrFqdn")
				assertDecisionJSONContains(t, err, "invalid mount list: /var/run/secrets/kubernetes.io/serviceaccount")
			}
		}

		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 25, Rand: testRand}); err != nil {
		t.Errorf("Test_Rego_PlatformRules_InFragment2 failed: %v", err)
	}
}

// Test platform rules and container both in main policy
func Test_Rego_PlatformRules_InPolicy1(t *testing.T) {
	// We don't actually use fragment in this test, but need some value as
	// placeholder.
	fragmentFeed := testDataGenerator.uniqueFragmentFeed()
	fragmentIssuer := testDataGenerator.uniqueFragmentIssuer()

	rego := getPolicyCode_PolicyWithPlatformRules(fragmentFeed, fragmentIssuer)
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	p, err := newRegoPolicy(rego,
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts), testOSType)
	if err != nil {
		t.Errorf("unable to create policy with platform rules: %v", err)
	}

	container := &securityPolicyContainer{
		Command: []string{"bash"},
		EnvRules: []EnvRuleConfig{
			{
				Required:      true,
				UseNameValue:  true,
				Name:          "Fabric_NodeIPOrFqdn",
				NameStrategy:  EnvVarRuleString,
				Value:         "10.0.0.1",
				ValueStrategy: EnvVarRuleString,
			},
		},
		Layers: []string{
			paramTestImageBaseLayer,
		},
		WorkingDir: "/",
		Mounts: []mountInternal{
			{
				Source:      "sandbox:///tmp/atlas/emptydir/.+",
				Destination: "/var/run/secrets/kubernetes.io/serviceaccount",
				Type:        "bind",
				Options:     []string{"rbind", "rshared", "ro"},
			},
		},
		User: UserConfig{
			UserIDName: generateIDNameConfig(testRand),
			GroupIDNames: []IDNameConfig{
				generateIDNameConfig(testRand),
			},
			Umask: "0022",
		},
		Capabilities: &capabilitiesInternal{
			Ambient:     []string{},
			Bounding:    []string{},
			Effective:   []string{},
			Inheritable: []string{},
			Permitted:   []string{},
		},
	}
	containerID, err := mountImageForContainer(p, container)
	if err != nil {
		t.Fatalf("failed to mount image for container: %v", err)
	}

	tc, err := createTestContainerSpec(&generatedConstraints{
		ctx: context.Background(),
	}, containerID, container, false, p, defaultMounts, privilegedMounts)
	if err != nil {
		t.Fatalf("failed to create test container spec: %v", err)
	}

	envsToKeep, _, _, err := tc.policy.EnforceCreateContainerPolicy(tc.ctx, tc.sandboxID, tc.containerID, tc.argList, tc.envList, tc.workingDir, tc.mounts, false, tc.noNewPrivileges, tc.user, tc.groups, tc.umask, tc.capabilities, tc.seccomp)

	// getting an error means something is broken
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(tc.envList, envsToKeep) {
		t.Fatalf("expected envs to keep = %v, got %v", tc.envList, envsToKeep)
	}
}

// Test platform rule in main policy, container in fragment
func Test_Rego_PlatformRules_InPolicy2(t *testing.T) {
	// Generate a random fragment. We only have one "slot" in
	// policy_with_platform_rules.rego for an external fragment so we only do
	// one.  generateFragments' argument is only a minimum, so truncate to one to
	// keep selectFragmentsFromConstraints' random pick aligned with
	// fragments[0] below.
	fragments := generateFragments(testRand, 1)[:1]
	containerFragments := selectFragmentsFromConstraints(&generatedConstraints{
		fragments: fragments,
	}, 1, []string{"containers"}, []string{}, false, frameworkVersion, false)
	containers := make([]*regoFragmentContainer, len(containerFragments))

	for i, fragment := range containerFragments {
		containers[i] = makeContainerFromGeneratedFragment(fragment)

		containers[i].envList = append(containers[i].envList, "Fabric_NodeIPOrFqdn=10.0.0.1")
		containers[i].mounts = append(containers[i].mounts, oci.Mount{
			Source:      fmt.Sprintf("/run/gcs/c/%s/sandboxMounts/tmp/atlas/emptydir/serviceaccount", containers[i].sandboxID),
			Destination: "/var/run/secrets/kubernetes.io/serviceaccount",
			Type:        "bind",
			Options:     []string{"rbind", "rshared", "ro"},
		})

		code := fragment.constraints.toFragment().marshalRego()
		fragment.code = setFrameworkVersion(code, frameworkVersion)
	}

	rego := getPolicyCode_PolicyWithPlatformRules(fragments[0].feed, fragments[0].issuer)
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	p, err := newRegoPolicy(rego,
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts), testOSType)
	if err != nil {
		t.Fatalf("unable to create policy with platform rules: %v", err)
	}

	for _, containerFragment := range containerFragments {
		err = p.LoadFragment(context.Background(), LoadFragmentOptions{Issuer: containerFragment.info.issuer, Feed: containerFragment.info.feed, Rego: containerFragment.code})
		if err != nil {
			t.Fatalf("failed to load container fragment: %v", err)
		}
	}

	for _, container := range containers {
		containerID, err := mountImageForContainer(p, container.container)
		if err != nil {
			t.Fatalf("failed to mount image for container: %v", err)
		}

		_, _, _, err = p.EnforceCreateContainerPolicy(context.Background(),
			container.sandboxID,
			containerID,
			copyStrings(container.container.Command),
			copyStrings(container.envList),
			container.container.WorkingDir,
			copyMounts(container.mounts),
			false,
			container.container.NoNewPrivileges,
			container.user,
			container.groups,
			container.container.User.Umask,
			container.capabilities,
			container.seccomp,
		)

		if err != nil {
			t.Fatalf("unable to create container from fragment: %v", err)
		}
	}
}

type getUserInfoTestCase struct {
	userStrs           []string
	additionalGIDs     []uint32
	expectErr          bool
	expectedUID        int
	expectedGIDs       []int
	expectedUsername   string
	expectedGroupNames []string
}

func testGetUserInfo(t *testing.T, tc getUserInfoTestCase, userStr string, regoEnforcer *regoEnforcer, testDir string) {
	testName := userStr
	if userStr == "" {
		testName = "(empty)"
	}
	if len(tc.additionalGIDs) > 0 {
		testName += " additionalGIDs="
		for i, gid := range tc.additionalGIDs {
			if i > 0 {
				testName += ","
			}
			testName += fmt.Sprintf("%d", gid)
		}
	}
	t.Run(testName, func(t *testing.T) {
		ociProcess := &oci.Process{
			User: oci.User{
				UID:            0,
				GID:            0,
				Umask:          nil,
				Username:       userStr,
				AdditionalGids: tc.additionalGIDs,
			},
		}
		userIDName, groupIDNames, umask, err := regoEnforcer.GetUserInfo(ociProcess, testDir)
		if tc.expectErr {
			if err == nil {
				t.Errorf("Expected error for userStr %q, but succeed", userStr)
			}
			return
		}
		if err != nil {
			t.Errorf("GetUserInfo failed for userStr %q: %v", userStr, err)
			return
		}
		if userIDName.ID != fmt.Sprintf("%d", tc.expectedUID) {
			t.Errorf("Expected UID %d, got %s", tc.expectedUID, userIDName.ID)
		}
		if userIDName.Name != tc.expectedUsername {
			t.Errorf("Expected username %s, got %s", tc.expectedUsername, userIDName.Name)
		}
		groupIDs := make([]int, 0, len(groupIDNames))
		for _, groupIDName := range groupIDNames {
			gid, err := strconv.Atoi(groupIDName.ID)
			if err != nil {
				t.Errorf("Returned group ID %s is not a valid integer", groupIDName.ID)
			}
			groupIDs = append(groupIDs, gid)
		}
		if !slices.Equal(groupIDs, tc.expectedGIDs) {
			t.Errorf("Expected group IDs %v, got %v", tc.expectedGIDs, groupIDs)
		}
		groupNames := make([]string, 0, len(groupIDNames))
		for _, groupIDName := range groupIDNames {
			groupNames = append(groupNames, groupIDName.Name)
		}
		if !slices.Equal(groupNames, tc.expectedGroupNames) {
			t.Errorf("Expected group names %v, got %v", tc.expectedGroupNames, groupNames)
		}
		defaultUmask := "0022"
		if umask != defaultUmask {
			t.Errorf("Expected umask '%s', got '%s'", defaultUmask, umask)
		}
	})
}

// substituteUVMPath substitutes mount prefix to an appropriate path inside
// UVM. At policy generation time, it's impossible to tell what the sandboxID
// will be, so the prefix substitution needs to happen during runtime.
func substituteUVMPath(sandboxID string, m mountInternal) mountInternal {
	if strings.HasPrefix(m.Source, guestpath.SandboxMountPrefix) {
		m.Source = specInternal.SandboxMountSource(sandboxID, m.Source)
	} else if strings.HasPrefix(m.Source, guestpath.HugePagesMountPrefix) {
		m.Source = specInternal.HugePagesMountSource(sandboxID, m.Source)
	}
	return m
}

// setupSandboxSysfsTest builds a policy with exactly two containers: a
// non-elevated container that the test request will match (acting as the
// sandbox/pause container in the policy) and a separate elevated container so
// that candidate_containers has at least one container with allow_elevated set
// - this gates the sandbox sysfs carve-out in framework.rego.
//
// DefaultCRIMounts() is used as the policy's default mount set so the /sys
// "ro" mount is in data.defaultMounts.
func setupSandboxSysfsTest(t *testing.T, workloadIsPrivileged bool) (
	policy *regoEnforcer,
	sandboxContainer *securityPolicyContainer,
	containerID string,
	envList []string,
	user IDName,
	groups []IDName,
	capabilities *oci.LinuxCapabilities,
) {
	t.Helper()

	gc := generateConstraints(testRand, 2)
	for len(gc.containers) < 2 {
		// Force exactly two containers if generator under-generated.
		gc.containers = append(gc.containers, generateConstraintsContainer(testRand, 1, maxLayersInGeneratedContainer))
	}

	// containers[0] is the one the test will exercise: act as the pause
	// container, never elevated. Strip its own mount constraints so the
	// input mount list is matched purely against defaultMounts and the
	// sandbox carve-out.
	sandboxContainer = gc.containers[0]
	sandboxContainer.AllowElevated = false
	sandboxContainer.Mounts = nil

	gc.containers[1].AllowElevated = workloadIsPrivileged

	defaultMounts := DefaultCRIMounts()
	privilegedMounts := DefaultCRIPrivilegedMounts()

	var err error
	policy, err = newRegoPolicy(gc.toPolicy().marshalRego(), defaultMounts, privilegedMounts, testOSType)
	if err != nil {
		t.Fatalf("failed to create policy: %v", err)
	}

	containerID, err = mountImageForContainer(policy, sandboxContainer)
	if err != nil {
		t.Fatalf("failed to mount image for sandbox container: %v", err)
	}

	envList = buildEnvironmentVariablesFromEnvRules(sandboxContainer.EnvRules, testRand)
	user = buildIDNameFromConfig(sandboxContainer.User.UserIDName, testRand)
	groups = buildGroupIDNamesFromUser(sandboxContainer.User, testRand)
	capsExternal := copyLinuxCapabilities(sandboxContainer.Capabilities.toExternal())
	capabilities = &capsExternal
	return policy, sandboxContainer, containerID, envList, user, groups, capabilities
}

// sysfsMount returns a /sys sysfs mount with the given mode ("ro" or "rw"),
// matching the option set produced by containerd's CRI sandbox spec.
func sysfsMount(mode string) oci.Mount {
	return oci.Mount{
		Source:      "sysfs",
		Destination: "/sys",
		Type:        "sysfs",
		Options:     []string{"nosuid", "noexec", "nodev", mode},
	}
}

func Test_Rego_SandboxSysfsCarveOut(t *testing.T) {
	cases := []struct {
		name                 string
		isSandboxContainer   bool
		mode                 string
		expectAllowed        bool
		workloadIsPrivileged bool
	}{
		{"sandbox_ro", true, "ro", true, true},
		{"sandbox_rw", true, "rw", true, true},
		// sysfs rw is allowed for sandbox containers even if no container in
		// the policy is elevated (a future fragment might allow elevation).
		{"sandbox_rw_no_elevated_workload", true, "rw", true, false},
		{"non_sandbox_ro", false, "ro", true, false},
		{"non_sandbox_rw", false, "rw", false, false},
		{"non_sandbox_rw_elevated_workload", false, "rw", false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Each subtest gets its own policy because a successful
			// create_container records the container as "started" and a
			// second call for the same containerID would be denied.
			policy, sandboxContainer, containerID, envList, user, groups, capabilities :=
				setupSandboxSysfsTest(t, tc.workloadIsPrivileged)
			noNewPriv := sandboxContainer.NoNewPrivileges
			privileged := false
			mounts := []oci.Mount{sysfsMount(tc.mode)}
			_, _, _, err := policy.EnforceCreateContainerPolicyV2(
				context.Background(),
				containerID,
				sandboxContainer.Command,
				envList,
				sandboxContainer.WorkingDir,
				mounts,
				user,
				&CreateContainerOptions{
					SandboxID:            testDataGenerator.uniqueSandboxID(),
					Privileged:           &privileged,
					NoNewPrivileges:      &noNewPriv,
					Groups:               groups,
					Umask:                sandboxContainer.User.Umask,
					Capabilities:         capabilities,
					SeccompProfileSHA256: sandboxContainer.SeccompProfileSHA256,
					IsSandboxContainer:   tc.isSandboxContainer,
				},
			)
			if tc.expectAllowed {
				if err != nil {
					t.Errorf("expected allowed, got error: %v", err)
				}
			} else {
				if err == nil {
					t.Errorf("expected denied, got allowed")
				} else {
					assertDecisionJSONContains(t, err, "invalid mount list", "/sys")
				}
			}
		})
	}
}

// Test_Rego_SandboxSysfsCarveOut_PrivilegedRequestDenied verifies that the
// sysfs carve-out for the sandbox container does NOT also grant privilege:
// even with IsSandboxContainer=true and the /sys rw mount accepted, if the
// host requests Privileged=true for a sandbox container whose policy entry
// does not allow elevation, create_container must still be denied.
func Test_Rego_SandboxSysfsCarveOut_PrivilegedRequestDenied(t *testing.T) {
	policy, sandboxContainer, containerID, envList, user, groups, capabilities :=
		setupSandboxSysfsTest(t, false)

	noNewPriv := sandboxContainer.NoNewPrivileges
	privileged := true
	mounts := []oci.Mount{sysfsMount("rw")}
	_, _, _, err := policy.EnforceCreateContainerPolicyV2(
		context.Background(),
		containerID,
		sandboxContainer.Command,
		envList,
		sandboxContainer.WorkingDir,
		mounts,
		user,
		&CreateContainerOptions{
			SandboxID:            testDataGenerator.uniqueSandboxID(),
			Privileged:           &privileged,
			NoNewPrivileges:      &noNewPriv,
			Groups:               groups,
			Umask:                sandboxContainer.User.Umask,
			Capabilities:         capabilities,
			SeccompProfileSHA256: sandboxContainer.SeccompProfileSHA256,
			IsSandboxContainer:   true,
		},
	)
	if err == nil {
		t.Fatal("expected create_container to be denied when Privileged=true for a non-elevated sandbox container, but it was allowed")
	}
	assertDecisionJSONContains(t, err, "privileged escalation not allowed")
}

func Test_Rego_EnforceMountBlockDevicePolicy_DefaultDenied(t *testing.T) {
	p := generateConstraints(testRand, 1)
	securityPolicy := p.toPolicy()
	policy, err := newRegoPolicy(securityPolicy.marshalRego(), []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("cannot make rego policy from constraints: %v", err)
	}

	target := testDataGenerator.uniqueLayerMountTarget()
	err = policy.EnforceMountBlockDevicePolicy(p.ctx, target)
	assertDecisionJSONContains(t, err, "blockdev mounts are not supported")

	err = policy.EnforceUnmountBlockDevicePolicy(p.ctx, target)
	assertDecisionJSONContains(t, err, "blockdev mounts are not supported")
}

func Test_Rego_EnforceMountBlockDevicePolicy_OpenDoor(t *testing.T) {
	policy, err := newRegoPolicy(openDoorRego, []oci.Mount{}, []oci.Mount{}, testOSType)
	if err != nil {
		t.Fatalf("cannot compile open door rego policy: %v", err)
	}

	target := testDataGenerator.uniqueLayerMountTarget()
	if err = policy.EnforceMountBlockDevicePolicy(context.Background(), target); err != nil {
		t.Errorf("open door should allow mount_blockdev, got: %v", err)
	}
	if err = policy.EnforceUnmountBlockDevicePolicy(context.Background(), target); err != nil {
		t.Errorf("open door should allow unmount_blockdev, got: %v", err)
	}
}

//go:embed fragment_test_policies/_container_common.rego.inc
var containerCommonCode string

//go:embed fragment_test_policies/simple_env_rule_param.rego
var simpleEnvRuleParamPolicyCode string

//go:embed fragment_test_policies/env_rule_param.rego
var envRuleParamPolicyCode string

//go:embed fragment_test_policies/env_rule_param_another_fragment.rego
var envRuleParamAnotherFragmentPolicyCode string

//go:embed fragment_test_policies/nested_importer.rego
var nestedImporterPolicyCode string

//go:embed fragment_test_policies/nested_importer_2.rego
var nestedImporter2PolicyCode string

//go:embed fragment_test_policies/nested_fragment.rego
var nestedFragmentPolicyCode string

//go:embed fragment_test_policies/param_on_command.rego
var paramOnCommandPolicyCode string

const paramTestImageBaseLayer = "0000000000000000000000000000000000000000000000000000000000000000"
const paramTestImageLayer1 = "1111111111111111111111111111111111111111111111111111111111111111"
const paramTestImageLayer2 = "2222222222222222222222222222222222222222222222222222222222222222"

func paramTestTemplateFragmentCode(code string) string {
	return strings.ReplaceAll(code, "@@CONTAINER_COMMON@@", containerCommonCode)
}

type mapOfAny map[string]interface{}

type fragmentCodeAndParameters struct {
	fragmentCode   string
	possibleParams []mapOfAny
}

func setupRegoFragmentParameterTest(
	t *testing.T,
	fragmentsToLoad []fragmentCodeAndParameters,
	allowSubfragments bool,
) (p *regoEnforcer) {
	fragmentImports := make([]*fragment, 0)

	includes := []string{
		"containers",
	}
	if allowSubfragments {
		includes = append(includes, "fragments")
	}
	topFragmentIssuer := testDataGenerator.uniqueFragmentIssuer()
	topFragmentFeedFmt := "feed_%d"

	for i_fragment, f := range fragmentsToLoad {
		for _, params := range f.possibleParams {
			importWithParams := fragment{
				issuer:     topFragmentIssuer,
				feed:       fmt.Sprintf(topFragmentFeedFmt, i_fragment),
				minimumSVN: "1",
				includes:   includes,
				parameters: params,
			}
			fragmentImports = append(fragmentImports, &importWithParams)
		}
	}

	gc := &generatedConstraints{
		fragments: fragmentImports,
		ctx:       context.Background(),
	}
	securityPolicy := gc.toPolicy()
	defaultMounts := generateMounts(testRand)
	privilegedMounts := generateMounts(testRand)

	policy, err := newRegoPolicy(securityPolicy.marshalRego(),
		toOCIMounts(defaultMounts),
		toOCIMounts(privilegedMounts), testOSType)
	if err != nil {
		t.Fatalf("failed to create rego policy: %v", err)
	}

	for i_fragment, f := range fragmentsToLoad {
		err = policy.LoadFragment(gc.ctx, LoadFragmentOptions{Issuer: topFragmentIssuer, Feed: fmt.Sprintf(topFragmentFeedFmt, i_fragment), Rego: paramTestTemplateFragmentCode(f.fragmentCode)})
		if err != nil {
			t.Fatalf("failed to load fragment: %v", err)
		}
	}

	return policy
}

func fragmentParameterTestCreateContainer(
	policy *regoEnforcer,
	envList []string,
	command []string,
	layers []string,
	expectedEnvListAfterEnforcement []string,
) (err error) {
	sandboxID := testDataGenerator.uniqueSandboxID()
	containerID := testDataGenerator.uniqueContainerID()
	ctx := context.Background()
	scratchDisk := getScratchDiskMountTarget(sandboxID)

	err = policy.EnforceRWDeviceMountPolicy(ctx, scratchDisk, true, true, "xfs")
	if err != nil {
		return fmt.Errorf("error mounting scratch disk: %v", err)
	}

	layerPaths := make([]string, len(layers))
	for i, layerHash := range layers {
		layerPath := testDataGenerator.uniqueLayerMountTarget()
		err = policy.EnforceDeviceMountPolicy(ctx, layerPath, layerHash)
		if err != nil {
			return fmt.Errorf("error mounting layer %s: %v", layerHash, err)
		}
		layerPaths[len(layers)-i-1] = layerPath
	}

	overlayTarget := getOverlayMountTarget(containerID)

	// see NOTE_TESTCOPY
	err = policy.EnforceOverlayMountPolicy(ctx, containerID, copyStrings(layerPaths), overlayTarget)
	if err != nil {
		return fmt.Errorf("error mounting filesystem: %v", err)
	}

	envToKeep, _, _, err := policy.EnforceCreateContainerPolicy(
		ctx,
		sandboxID,
		containerID,
		copyStrings(command),
		copyStrings(envList),
		"/",
		[]oci.Mount{},
		false,
		false,
		IDName{
			ID: "0",
		},
		[]IDName{
			{ID: "0"},
		},
		"0022",
		&oci.LinuxCapabilities{},
		"",
	)
	if err != nil {
		return err
	}
	if expectedEnvListAfterEnforcement != nil {
		if !areStringArraysEqual(envToKeep, expectedEnvListAfterEnforcement) {
			return fmt.Errorf("environment variables after enforcement do not match expected values.\nExpected: %v\nActual: %v",
				expectedEnvListAfterEnforcement,
				envToKeep)
		}
	}
	return nil
}

func fragmentParameterTestCheckOneEnv(
	t *testing.T,
	p *regoEnforcer,
	expectAllowEnvs []string,
	expectDenyEnvs []string,
) {
	t.Helper()

	fragmentParameterTestCheckOneEnvWithLayer(t, p, []string{paramTestImageBaseLayer}, expectAllowEnvs, expectDenyEnvs)
}

func fragmentParameterTestCheckMultipleEnv(
	t *testing.T,
	p *regoEnforcer,
	expectAllowEnvs [][]string,
	expectDenyEnvs [][]string,
) {
	t.Helper()

	fragmentParameterTestCheckMultipleEnvWithLayer(t, p, []string{paramTestImageBaseLayer}, expectAllowEnvs, expectDenyEnvs)
}

func fragmentParameterTestCheckMultipleEnvWithLayer(
	t *testing.T,
	p *regoEnforcer,
	layerHashs []string,
	expectAllowEnvs [][]string,
	expectDenyEnvs [][]string,
) {
	t.Helper()

	for _, envs := range expectAllowEnvs {
		err := fragmentParameterTestCreateContainer(p, envs, []string{"init"}, layerHashs, envs)
		if err != nil {
			t.Errorf("expected to allow env list %v, but got error: %v", envs, err)
		}
	}

	for _, envs := range expectDenyEnvs {
		err := fragmentParameterTestCreateContainer(p, envs, []string{"init"}, layerHashs, nil)
		if err == nil {
			t.Errorf("expected to deny env list %v, but got no error", envs)
			continue
		}
		assertDecisionJSONContains(t, err, "invalid env list")
	}
}

func fragmentParameterTestCheckOneEnvWithLayer(
	t *testing.T,
	p *regoEnforcer,
	layerHashs []string,
	expectAllowEnvs []string,
	expectDenyEnvs []string,
) {
	t.Helper()

	for _, env := range expectAllowEnvs {
		err := fragmentParameterTestCreateContainer(p, []string{
			env,
		}, []string{"init"}, layerHashs, []string{
			env,
		})
		if err != nil {
			t.Errorf("expected to allow env %q, but got error: %v", env, err)
		}
	}

	for _, env := range expectDenyEnvs {
		err := fragmentParameterTestCreateContainer(p, []string{
			env,
		}, []string{"init"}, layerHashs, nil)
		if err == nil {
			t.Errorf("expected to deny env %q, but got no error", env)
			continue
		}
		assertDecisionJSONContains(t, err, "invalid env list")
	}
}

//go:embed fragment_test_policies/platform_rules.rego
var platformRulesFragmentPolicyCode string

//go:embed policy_with_platform_rules.rego
var policyWithPlatformRules string

func getPolicyCode_PolicyWithPlatformRules(fragmentFeed, fragmentIssuer string) string {
	s := policyWithPlatformRules
	s = strings.ReplaceAll(s, "@@API_VERSION@@", apiVersion)
	s = strings.ReplaceAll(s, "@@FRAMEWORK_VERSION@@", frameworkVersion)
	s = strings.ReplaceAll(s, "@@FRAGMENT_FEED@@", fragmentFeed)
	s = strings.ReplaceAll(s, "@@FRAGMENT_ISSUER@@", fragmentIssuer)
	return s
}
