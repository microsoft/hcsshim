package annotations

// General annotations.
const (
	// KubernetesContainerType is the annotation used by CRI to define the `ContainerType`.
	KubernetesContainerType = "io.kubernetes.cri.container-type"

	// KubernetesSandboxID is the annotation used by CRI to define the
	// KubernetesContainerType == "sandbox"` ID.
	KubernetesSandboxID = "io.kubernetes.cri.sandbox-id"

	// WCOWReadyOnCreate is set by the runtime to true after creating a sandbox
	// namespace with ReadyOnCreate. False or unset retains the real pause container
	// for process-isolated Windows Pods.
	WCOWReadyOnCreate = "io.microsoft.wcow.ready-on-create"
)

// Container annotations.
const (
	// ContainerProcessDumpLocation specifies a path inside of containers to save process dumps to. As
	// the scratch space for a container is generally cleaned up after exit, this is best set to a volume mount of
	// some kind (vhd, bind mount, fileshare mount etc.)
	ContainerProcessDumpLocation = "io.microsoft.container.processdumplocation"
)

// Container resource annotations.
const (
	// ContainerMemorySizeInMB overrides the container memory size set
	// via the OCI spec.
	//
	// Note: This annotation is in MB. OCI is in Bytes. When using this override
	// the caller MUST use MB or sizing will be wrong.
	//
	// Note: This is only present because CRI does not (currently) have a
	// `WindowsPodSandboxConfig` for setting this correctly. It should not be
	// used via OCI runtimes and rather use
	// `spec.Windows.Resources.Memory.Limit`.
	ContainerMemorySizeInMB = "io.microsoft.container.memory.sizeinmb"

	// ContainerProcessorCount overrides the container processor count
	// set via the OCI spec.
	//
	// Note: For Windows Process Containers CPU Count/Limit/Weight are mutually
	// exclusive and the caller MUST only set one of the values.
	//
	// Note: This is only present because CRI does not (currently) have a
	// `WindowsPodSandboxConfig` for setting this correctly. It should not be
	// used via OCI runtimes and rather use `spec.Windows.Resources.CPU.Count`.
	ContainerProcessorCount = "io.microsoft.container.processor.count"

	// ContainerProcessorLimit overrides the container processor limit
	// set via the OCI spec.
	//
	// Limit allows values 1 - 10,000 where 10,000 means 100% CPU. (And is the
	// default if omitted)
	//
	// Note: For Windows Process Containers CPU Count/Limit/Weight are mutually
	// exclusive and the caller MUST only set one of the values.
	//
	// Note: This is only present because CRI does not (currently) have a
	// `WindowsPodSandboxConfig` for setting this correctly. It should not be
	// used via OCI runtimes and rather use
	// `spec.Windows.Resources.CPU.Maximum`.
	ContainerProcessorLimit = "io.microsoft.container.processor.limit"

	// ContainerProcessorWeight overrides the container processor
	// weight set via the OCI spec.
	//
	// Weight allows values 0 - 10,000. (100 is the default)
	//
	// Note: For Windows Process Containers CPU Count/Limit/Weight are mutually
	// exclusive and the caller MUST only set one of the values.
	//
	// Note: This is only present because CRI does not (currently) have a
	// `WindowsPodSandboxConfig` for setting this correctly. It should not be
	// used via OCI runtimes and rather use `spec.Windows.Resources.CPU.Shares`.
	ContainerProcessorWeight = "io.microsoft.container.processor.weight"
)

// Container storage (Quality of Service) annotations.
const (
	// ContainerStorageQoSBandwidthMaximum overrides the container
	// storage bandwidth per second set via the OCI spec.
	//
	// Note: This is only present because CRI does not (currently) have a
	// `WindowsPodSandboxConfig` for setting this correctly. It should not be
	// used via OCI runtimes and rather use
	// `spec.Windows.Resources.Storage.Bps`.
	ContainerStorageQoSBandwidthMaximum = "io.microsoft.container.storage.qos.bandwidthmaximum"

	// ContainerStorageQoSIopsMaximum overrides the container storage
	// maximum iops set via the OCI spec.
	//
	// Note: This is only present because CRI does not (currently) have a
	// `WindowsPodSandboxConfig` for setting this correctly. It should not be
	// used via OCI runtimes and rather use
	// `spec.Windows.Resources.Storage.Iops`.
	ContainerStorageQoSIopsMaximum = "io.microsoft.container.storage.qos.iopsmaximum"
)

// LCOW container annotations.
const (

	// RLimitCore specifies the core rlimit value for a container. This will need to be set
	// in order to have core dumps generated for a given container.
	RLimitCore = "io.microsoft.lcow.rlimitcore"

	// LCOWDevShmSizeInKb specifies the size of LCOW /dev/shm.
	LCOWDevShmSizeInKb = "io.microsoft.lcow.shm.size-kb"

	// LCOWPrivileged is used to specify that the container should be run in privileged mode.
	LCOWPrivileged = "io.microsoft.virtualmachine.lcow.privileged"

	// LCOWHostNetwork specifies that the container should share the UVM's (host) network
	// namespace instead of creating its own. This is required for workloads that need
	// to communicate with the kernel via network-namespace-scoped netlink sockets
	// (e.g., iSCSI initiator using NETLINK_ISCSI).
	LCOWHostNetwork = "io.microsoft.virtualmachine.lcow.hostnetwork"

	// LCOWTeeLogPath specifies a path in the Linux uVM to write container's stdio to,
	// in addition to the usual vsock pipes.
	//
	// Functionally, it is similar to `LogDirectory` and `LogPath` for CRI, but within the guest
	// rather than on the host.
	//
	// See [LCOWTeeLogDirMount] for more info.
	LCOWTeeLogPath = "io.microsoft.container.lcow.tee-log-path"

	// LCOWLogPathMount is the destination to mount the log directory containing files specified
	// by the [LCOWTeeLogPath] annotation in order to make them available within the container.
	// The log directory is backed by the sandbox (pause container) scratch VHD, and can
	// be considered a special case sandbox mount.
	//
	// For example, if container A has the annotation:
	//
	// 	"io.microsoft.container.lcow.tee-log-path" = "dir/a.logs"
	//
	// And container B has the annotation:
	//
	// 	"io.microsoft.container.lcow.tee-log-dir-mount" = "var/logs/containers"
	//
	// Then container B will be able to read the logs written to by container A at the path:
	//
	// 	/var/logs/containers/dir/a.logs
	LCOWTeeLogDirMount = "io.microsoft.container.lcow.tee-log-dir-mount"
)

// LCOW multipod annotations enables multipod and warmpooling.
const (
	// SkipPodNetworking is the annotation to skip networking setup for the pod.
	// This prevents errors from being raised when the pod is created without endpoints. Boolean.
	SkipPodNetworking = "io.microsoft.cri.skip-pod-networking"

	// TenantSandboxID is the annotation to specify the ID of an existing tenant sandbox
	// to use for the pod sandbox. If present, the pod will join the specified tenant sandbox. String.
	TenantSandboxID = "io.microsoft.cri.tenant-sandbox-id"

	// VirtualPodID is the annotation to specify the pod ID not associated with a shim
	// that a container should be placed in. This is used for multipod scenarios. String.
	VirtualPodID = "io.microsoft.cri.virtual-pod-id"
)

// LCOW integrity protection and confidential container annotations.
const (
	// DmVerityCreateArgs specifies the `dm-mod.create` parameters to kernel and enables integrity protection of
	// the rootfs.
	DmVerityCreateArgs = "io.microsoft.virtualmachine.lcow.dmverity-create-args"

	// DmVerityMode specifies whether the rootfs is expected to be presented as a standalone SCSI attachment,
	// in which case the UVM boots with dm-verity.
	DmVerityMode = "io.microsoft.virtualmachine.lcow.dmverity-mode"

	// DmVerityRootFsVhd specifies the path of the VHD (with embedded dmverity data) file to use if required.
	// Only applies in SNP mode.
	DmVerityRootFsVhd = "io.microsoft.virtualmachine.lcow.dmverity-rootfs-vhd"

	// LCOWEncryptedScratchDisk indicates whether or not the container scratch disks
	// should be encrypted or not.
	//
	// LCOW only.
	LCOWEncryptedScratchDisk = "io.microsoft.virtualmachine.storage.scratch.encrypted"
	// Deprecated: use [LCOWEncryptedScratchDisk] instead.
	EncryptedScratchDisk = LCOWEncryptedScratchDisk

	// LCOWGuestStateFile specifies the path of the vmgs file to use if required. Only applies in SNP mode.
	LCOWGuestStateFile = "io.microsoft.virtualmachine.lcow.gueststatefile"
	// Deprecated: use [LCOWGuestStateFile] instead.
	GuestStateFile = LCOWGuestStateFile

	// LCOWHclEnabled specifies whether to enable the host compatibility layer.
	LCOWHclEnabled = "io.microsoft.virtualmachine.lcow.hcl-enabled"
	// Deprecated: use [LCOWHclEnabled] instead.
	HclEnabled = LCOWHclEnabled

	// LCOWHostAMDCertificate specifies the filename of the AMD certificates to be passed to UVM.
	// The certificate is expected to be located in the same directory as the shim executable.
	LCOWHostAMDCertificate = "io.microsoft.virtualmachine.lcow.amd-certificate"
	// Deprecated: use [LCOWHostAMDCertificate] instead.
	HostAMDCertificate = LCOWHostAMDCertificate

	// NoSecurityHardware allows us, when it is set to true, to do testing and development without requiring SNP hardware.
	//
	NoSecurityHardware = "io.microsoft.virtualmachine.no_security_hardware"

	// LCOWSecurityPolicy is used to specify a security policy for opengcs to enforce.
	LCOWSecurityPolicy = "io.microsoft.virtualmachine.lcow.securitypolicy"
	// Deprecated: use [LCOWSecurityPolicy] instead.
	SecurityPolicy = LCOWSecurityPolicy

	// LCOWSecurityPolicyEnforcer is used to specify which enforcer to initialize (open-door, standard or rego).
	// This allows for better fallback mechanics.
	LCOWSecurityPolicyEnforcer = "io.microsoft.virtualmachine.lcow.enforcer"
	// Deprecated: use [LCOWSecurityPolicyEnforcer] instead.
	SecurityPolicyEnforcer = LCOWSecurityPolicyEnforcer

	// LCOWSecurityPolicyEnv specifies if confidential containers' related information
	// should be written to containers' rootfs. The filenames and location are defined
	// by securitypolicy.PolicyFilename, securitypolicy.HostAMDCertFilename and
	// securitypolicy.ReferenceInfoFilename.
	LCOWSecurityPolicyEnv = "io.microsoft.virtualmachine.lcow.securitypolicy.env"
	// Deprecated: use [LCOWSecurityPolicyEnv] instead.
	UVMSecurityPolicyEnv = LCOWSecurityPolicyEnv

	// LCOWReferenceInfoFile specifies the filename of a signed UVM reference file to be passed to UVM.
	LCOWReferenceInfoFile = "io.microsoft.virtualmachine.lcow.uvm-reference-info-file"
	// Deprecated: use [LCOWReferenceInfoFile] instead.
	UVMReferenceInfoFile = LCOWReferenceInfoFile
)

// WCOW container annotations.
const (
	// DeviceExtensions contains a comma separated list of full paths to device extension files.
	// The content of these are added to a container's hcs create document.
	DeviceExtensions = "io.microsoft.container.wcow.deviceextensions"

	// HostProcessRootfsLocation indicates where the rootfs for a host process container should be located. If file binding support is
	// available (Windows versions 20H1 and up) this will be the absolute path where the rootfs for a container will be located on the host
	// and will be unique per container. On < 20H1 hosts, the location will be C:\<path-supplied>\<containerID>. So for example, if the value
	// supplied was C:\rootfs and the container's ID is 12345678 the rootfs will be located at C:\rootfs\12345678.
	HostProcessRootfsLocation = "microsoft.com/hostprocess-rootfs-location"

	// WCOWDisableGMSA disables providing gMSA (Group Managed Service Accounts) to
	// a WCOW container.
	WCOWDisableGMSA = "io.microsoft.container.wcow.gmsa.disable"

	// WCOWProcessDumpType specifies the type of dump to create when generating a local user mode
	// process dump for Windows containers. The supported options are "mini", and "full".
	// See DumpType: https://docs.microsoft.com/en-us/windows/win32/wer/collecting-user-mode-dumps
	WCOWProcessDumpType = "io.microsoft.wcow.processdumptype"

	// WCOWProcessDumpCount specifies the maximum number of dumps to be collected in the specified
	// ContainerProcessDumpLocation path. When the maximum value is exceeded, the oldest dump file in the
	// folder will be replaced by the new dump file. The default value is 10.
	WCOWProcessDumpCount = "io.microsoft.wcow.processdumpcount"
)

// WCOW confidential container related annotations
const (
	// WCOWGuestStateFile allows overriding the default VMGS path.
	WCOWGuestStateFile = "io.microsoft.virtualmachine.wcow.gueststatefile"

	// WCOWSecurityPolicy is used to specify a security policy for WCOW containers to enforce.
	WCOWSecurityPolicy = "io.microsoft.virtualmachine.wcow.securitypolicy"

	// WCOWSecurityPolicyEnforcer is used to specify which enforcer to
	// initialize for WCOW (open-door, standard or rego).  This allows for better
	// fallback mechanics.
	WCOWSecurityPolicyEnforcer = "io.microsoft.virtualmachine.wcow.enforcer"

	// The certificate is expected to be located in the same directory as the shim executable.
	WCOWHostAMDCertificate = "io.microsoft.virtualmachine.wcow.amd-certificate"

	// WCOWSecurityPolicyEnv specifies if confidential containers' related information
	// should be written to containers' rootfs. The filenames and location are defined
	// by securitypolicy.PolicyFilename, securitypolicy.HostAMDCertFilename and
	// securitypolicy.ReferenceInfoFilename.
	WCOWSecurityPolicyEnv = "io.microsoft.virtualmachine.wcow.securitypolicy.env"

	// WCOWReferenceInfoFile specifies the filename of a signed UVM reference file to be passed to UVM.
	WCOWReferenceInfoFile = "io.microsoft.virtualmachine.wcow.uvm-reference-info-file"

	// WCOWIsolationType allows overriding isolation type of a confidential pod.
	// Default is "SecureNestedPaging" and valid override values are
	// "VirtualizationBasedSecurity" and "GuestStateOnly"
	WCOWIsolationType = "io.microsoft.virtualmachine.wcow.isolation_type"

	// Allows disabling secure boot for testing and debugging scenarios, secure boot doesn't apply to confidential LCOW so
	// this is a WCOW only config
	WCOWDisableSecureBoot = "io.microsoft.virtualmachine.wcow.no_secure_boot"

	// Attaches the EFI/boot VHD in the writable mode (instead of the default read-only mode). This is usually required
	// when debugging boot to capture bootstat traces.
	WCOWWritableEFI = "io.microsoft.virtualmachine.wcow.writable_efi"

	// WCOWDebugMode enables debug mode for confidential WCOW. When enabled, the per-UVM boot/EFI VHD and
	// scratch VHD are saved to WCOWDebugDataPath when the UVM is torn down, so they can be inspected for
	// troubleshooting (e.g. boot failures). To also capture the bootstat trace in the saved boot/EFI VHD,
	// enable WCOWWritableEFI alongside this option. This option is only valid for confidential WCOW and
	// requires WCOWDebugDataPath to be set to a non-empty path.
	WCOWDebugMode = "io.microsoft.wcow.debug"

	// WCOWDebugDataPath specifies the directory to which the boot/EFI VHD and scratch VHD are saved when
	// WCOWDebugMode is enabled. The directory is created if it does not exist and the saved files are
	// prefixed with the UVM id to avoid collisions when multiple UVMs share the directory.
	WCOWDebugDataPath = "io.microsoft.wcow.debug_data_path"
)

// WCOW host process container annotations.
const (
	// HostProcessInheritUser indicates whether to ignore the username passed in to run a host process
	// container as and instead inherit the user token from the executable that is launching the container process.
	HostProcessInheritUser = "microsoft.com/hostprocess-inherit-user"

	// HostProcessContainer indicates to launch a host process container (job container in this repository).
	HostProcessContainer = "microsoft.com/hostprocess-container"

	// DisableHostProcessContainer disables the ability to start a host process container (job container in this repository).
	DisableHostProcessContainer = "microsoft.com/disable-hostprocess-container"
)

// uVM annotations.
const (
	// BootFilesRootPath indicates the path to find the boot files to use when creating the UVM. It applies
	// to LCOW and confidential WCOW (where it locates boot.vhd, rootfs.vhd, VMGS, and reference info). If
	// unset, a platform-specific default location is used.
	BootFilesRootPath = "io.microsoft.virtualmachine.bootfilesrootpath"

	// DumpDirectoryPath provides a path to the directory in which dumps for a UVM will be collected in
	// case the UVM crashes.
	DumpDirectoryPath = "io.microsoft.virtualmachine.dump-directory-path"

	// DisableWritableFileShares disables adding any writable fileshares to the UVM.
	DisableWritableFileShares = "io.microsoft.virtualmachine.fileshares.disablewritable"

	// VirtualMachineKernelDrivers indicates what drivers to install in the pod.
	// This value should contain a list of comma separated directories containing all
	// files and information needed to install given driver(s). For windows, this may
	// include .sys, .inf, .cer, and/or other files used during standard installation with pnputil.
	// For LCOW, this may include a vhd file that contains kernel modules as *.ko files.
	VirtualMachineKernelDrivers = "io.microsoft.virtualmachine.kerneldrivers"
)

// Confidential UVM annotations.
const (
	// UVMHashEnvelopeReferenceInfoFile specifies the filename of a hash envelope signed UVM reference file to be passed to UVM.
	UVMHashEnvelopeReferenceInfoFile = "io.microsoft.virtualmachine.uvm-hash-envelope-reference-info-file"
)

// uVM CPU annotations.
const (
	// CPUGroupID specifies the cpugroup ID that a UVM should be assigned to, if any.
	// Passing this annotation together with ResourcePartitionID will result in an error.
	CPUGroupID = "io.microsoft.virtualmachine.cpugroup.id"

	// ProcessorCount overrides the hypervisor isolated vCPU count set
	// via the OCI spec.
	//
	// Note: Unlike Windows process isolated container QoS Count/Limt/Weight on
	// the UVM are not mutually exclusive and can be set together.
	ProcessorCount = "io.microsoft.virtualmachine.computetopology.processor.count"

	// ProcessorLimit overrides the hypervisor isolated vCPU limit set
	// via the OCI spec.
	//
	// Limit allows values 1 - 100,000 where 100,000 means 100% CPU. (And is the
	// default if omitted)
	//
	// Note: Unlike Windows process isolated container QoS Count/Limt/Weight on
	// the UVM are not mutually exclusive and can be set together.
	ProcessorLimit = "io.microsoft.virtualmachine.computetopology.processor.limit"

	// ProcessorWeight overrides the hypervisor isolated vCPU weight set
	// via the OCI spec.
	//
	// Weight allows values 0 - 10,000. (100 is the default if omitted)
	//
	// Note: Unlike Windows process isolated container QoS Count/Limt/Weight on
	// the UVM are not mutually exclusive and can be set together.
	ProcessorWeight = "io.microsoft.virtualmachine.computetopology.processor.weight"
)

// uVM memory annotations.
const (
	// AllowOvercommit indicates if we should allow over commit memory for UVM.
	// Defaults to true. For physical backed memory, set to false.
	AllowOvercommit = "io.microsoft.virtualmachine.computetopology.memory.allowovercommit"

	// EnableDeferredCommit indicates if we should allow deferred memory commit for UVM.
	// Defaults to false. For virtual memory with deferred commit, set to true.
	EnableDeferredCommit = "io.microsoft.virtualmachine.computetopology.memory.enabledeferredcommit"

	// EnableColdDiscardHint indicates whether to enable cold discard hint, which allows the UVM
	// to trim non-zeroed pages from the working set (if supported by the guest operating system).
	EnableColdDiscardHint = "io.microsoft.virtualmachine.computetopology.memory.enablecolddiscardhint"

	// FullyPhysicallyBacked indicates that the UVM should use physically backed memory only,
	// including for additional devices added later.
	FullyPhysicallyBacked = "io.microsoft.virtualmachine.fullyphysicallybacked"

	// MemorySizeInMB overrides the container memory size set via the
	// OCI spec.
	//
	// Note: This annotation is in MB. OCI is in Bytes. When using this override
	// the caller MUST use MB or sizing will be wrong.
	MemorySizeInMB = "io.microsoft.virtualmachine.computetopology.memory.sizeinmb"

	// MemoryLowMMIOGapInMB indicates the low MMIO gap in MB.
	MemoryLowMMIOGapInMB = "io.microsoft.virtualmachine.computetopology.memory.lowmmiogapinmb"

	// MemoryHighMMIOBaseInMB indicates the high MMIO base in MB.
	MemoryHighMMIOBaseInMB = "io.microsoft.virtualmachine.computetopology.memory.highmmiobaseinmb"

	// MemoryHighMMIOGapInMB indicates the high MMIO gap in MB.
	MemoryHighMMIOGapInMB = "io.microsoft.virtualmachine.computetopology.memory.highmmiogapinmb"
)

// uVM NUMA annotations.
const (
	// NumaMaximumProcessorsPerNode is the maximum number of processors per vNUMA node.
	// This should be used for implicit vNUMA topology.
	NumaMaximumProcessorsPerNode = "io.microsoft.virtualmachine.computetopology.processor.numa.max-processors-per-node"

	// NumaMaximumMemorySizePerNode is the maximum memory size (in MB) per vNUMA node.
	// This should be used for implicit vNUMA topology.
	NumaMaximumMemorySizePerNode = "io.microsoft.virtualmachine.computetopology.processor.numa.max-size-per-node"
	// Deprecated: Use [NumaMaximumMemorySizePerNode] instead.
	NumaMaximumSizePerNode = NumaMaximumMemorySizePerNode

	// NumaPreferredPhysicalNodes is an integer slice representing the preferred physical NUMA nodes.
	// This should be used for implicit vNUMA topology.
	NumaPreferredPhysicalNodes = "io.microsoft.virtualmachine.computetopology.numa.preferred-physical-nodes"

	// NumaMappedPhysicalNodes is an integer slice representing pNUMA to vNUMA mapping. pNUMA at index `i` will
	// be mapped to vNUMA number `i`. This should be used for explicit vNUMA topology.
	NumaMappedPhysicalNodes = "io.microsoft.virtualmachine.computetopology.numa.mapped-physical-nodes"

	// NumaCountOfProcessors is an integer slice representing the processor count for vNUMA.
	// The assumption is that vNUMA at index 0 will get the number of processors specified
	// at slice index 0, vNUMA at index 1 will get the number of processors at slice index 1 etc.
	// This should be used for explicit vNUMA topology.
	NumaCountOfProcessors = "io.microsoft.virtualmachine.computetopology.numa.count-of-processors"

	// NumaCountOfMemoryBlocks is an integer slice representing the number of memory blocks
	// assigned to vNUMA nodes. Similar to processor count, vNUMA at index 0 will be assigned
	// the number of memory blocks at slice index 0, vNUMA at index 1 will be assigned the
	// number of memory blocks at slice index 1, etc.
	// This should be used for explicit vNUMA topology.
	NumaCountOfMemoryBlocks = "io.microsoft.virtualmachine.computetopology.numa.count-of-memory-blocks"

	// ResourcePartitionID is a GUID string representing a resource partition ID the UVM should be associated with.
	// Resource partition will have its own CPU group, as a result this annotation cannot be used together with
	// CPUGroupID and will yield an error.
	ResourcePartitionID = "io.microsoft.virtualmachine.resource-partition-id"
)

// uVM storage (Quality of Service) annotations.
const (
	// StorageQoSBandwidthMaximum indicates the maximum number of bytes per second. If `0`
	// will default to the platform default.
	StorageQoSBandwidthMaximum = "io.microsoft.virtualmachine.storageqos.bandwidthmaximum"

	// StorageQoSIopsMaximum indicates the maximum number of Iops. If `0` will
	// default to the platform default.
	StorageQoSIopsMaximum = "io.microsoft.virtualmachine.storageqos.iopsmaximum"
)

// WCOW uVM annotations.
const (
	// DisableCompartmentNamespace sets whether to disable namespacing the network compartment in the UVM
	// for WCOW.
	DisableCompartmentNamespace = "io.microsoft.virtualmachine.disablecompartmentnamespace"

	// NoInheritHostTimezone specifies for the hosts timezone to not be inherited by the WCOW UVM. The UVM will be set to UTC time
	// as a default.
	NoInheritHostTimezone = "io.microsoft.virtualmachine.wcow.timezone.noinherit"

	// VSMBNoDirectMap specifies that no direct mapping should be used for any VSMBs added to the UVM.
	VSMBNoDirectMap = "io.microsoft.virtualmachine.wcow.virtualSMB.nodirectmap"

	// LogSources specifies the ETW providers to be set for the logging service as a base64-encoded JSON string.
	//
	// For example:
	//
	//	{
	//	  "logConfig": {
	//	    "sources": [
	//	      {
	//	        "type": "ETW",
	//	        "providers": [
	//	          {
	//	            "providerGuid": "80CE50DE-D264-4581-950D-ABADEEE0D340",
	//	            "providerName": "Microsoft.Windows.HyperV.Compute",
	//	            "level": "Information"
	//	          }
	//	        ]
	//	      }
	//	    ]
	//	  }
	//	}
	//
	// Would be encoded as:
	//
	// 	"io.microsoft.virtualmachine.forwardlogs.sources" =
	// 		"eyJsb2dDb25maWciOnsic291cmNlcyI6W3sidHlwZSI6IkVUVyIsInByb3ZpZGVycyI6W3sicHJvdmlkZXJHdWlkIjoiODBDRTUwREUtRDI2NC00NTgxLTk1MEQtQUJBREVFRTBEMzQwIiwicHJvdmlkZXJOYW1lIjoiTWljcm9zb2Z0LldpbmRvd3MuSHlwZXJWLkNvbXB1dGUiLCJsZXZlbCI6IkluZm9ybWF0aW9uIn1dfV19fQ=="
	LogSources = "io.microsoft.virtualmachine.forwardlogs.sources"

	// Specifies whether to enable forwarding logs to the host or not. Defaults to false for (non-confidential) WCOW, meaning logs will be forwarded to the host if LogSources is set. And true for confidential containers, meaning logs will not be forwarded to the host by default.
	LogForwardingEnabled = "io.microsoft.virtualmachine.forwardlogs.enable"

	// Specifies whether to enable default providers or not. Defaults to true.
	DefaultLogSourcesEnabled = "io.microsoft.virtualmachine.forwardlogs.defaultsources.enable"
)

// LCOW uVM annotations.
const (
	// DisableLCOWTimeSyncService is used to disable the chronyd time
	// synchronization service inside the LCOW UVM.
	DisableLCOWTimeSyncService = "io.microsoft.virtualmachine.lcow.timesync.disable"

	// KernelBootOptions is used to specify kernel options used while booting a linux kernel.
	KernelBootOptions = "io.microsoft.virtualmachine.lcow.kernelbootoptions"

	// KernelDirectBoot indicates that we should skip UEFI and boot directly to `kernel`.
	KernelDirectBoot = "io.microsoft.virtualmachine.lcow.kerneldirectboot"

	// PreferredRootFSType indicates what the preferred rootfs type should be for an LCOW UVM.
	// valid values are "initrd" or "vhd".
	PreferredRootFSType = "io.microsoft.virtualmachine.lcow.preferredrootfstype"

	// VPCIEnabled indicates that pci support should be enabled for the LCOW UVM.
	VPCIEnabled = "io.microsoft.virtualmachine.lcow.vpcienabled"

	// VPMemCount indicates the max number of vpmem devices that can be used on the UVM.
	VPMemCount = "io.microsoft.virtualmachine.devices.virtualpmem.maximumcount"

	// VPMemNoMultiMapping indicates that we should disable LCOW vpmem layer multi mapping.
	VPMemNoMultiMapping = "io.microsoft.virtualmachine.lcow.vpmem.nomultimapping"

	// VPMemSize indicates the size of the VPMem devices.
	VPMemSize = "io.microsoft.virtualmachine.devices.virtualpmem.maximumsizebytes"
)

// Networking annotations.
const (
	// NetworkConfigProxy holds the address of the network config proxy service.
	// If set, network setup will be attempted via ncproxy.
	NetworkConfigProxy = "io.microsoft.network.ncproxy"

	// NcproxyContainerID indicates whether or not to use the hcsshim container ID
	// when setting up ncproxy and computeagent.
	NcproxyContainerID = "io.microsoft.network.ncproxy.containerid"
)

// GPU annotations.
const (
	// GPUVHDPath overrides the default path to search for the gpu vhd.
	//
	// Deprecated: GPU VHDs are no longer supported.
	GPUVHDPath = "io.microsoft.lcow.gpuvhdpath"

	// ContainerGPUCapabilities specifies a comma-separated list of NVIDIA GPU capabilities.
	// Supported values are all, compat32, compute, display, graphics, ngx, utility, and video.
	ContainerGPUCapabilities = "io.microsoft.container.gpu.capabilities"
)

// Live Migration annotations.
const (
	// LiveMigrationSupportEnabled is a sandbox-scoped annotation that enables the live
	// migration feature set for a pod. When enabled, the pod is constrained to the subset
	// of features that are compatible with live migration.
	//
	// For example, the sandbox runs without the host-side GCS log listener,
	// since that listener is host-local and cannot survive migration.
	LiveMigrationSupportEnabled = "io.microsoft.migration.support-enabled"

	// LiveMigrationSourceContainerID is used only on the destination node during a live
	// migration. It is set on the NewTask request to identify the corresponding container
	// ID on the source node. The NewTask request will include the new resource paths for
	// the container identified by this annotation, allowing the destination to correlate
	// the migrated container with its original identity on the source.
	LiveMigrationSourceContainerID = "io.microsoft.migration.source-container-id"
)

// Expansion annotations.
const (
	// DisableUnsafeOperations disables several unsafe operations, such as writable
	// file share mounts, for hostile multi-tenant environments. See `AnnotationExpansions`
	// for more information.
	DisableUnsafeOperations = "io.microsoft.disable-unsafe-operations"
)

// See: [AnnotationExpansionMap].
//
// Deprecated: use [AnnotationExpansionMap] instead.
var AnnotationExpansions = AnnotationExpansionMap()

// AnnotationExpansionMap maps annotations into the array of annotations they will be expanded into.
// The expanded annotations will have the same value as the original.
// It is an error for the expansions to already exist and have a value that differs from the original.
func AnnotationExpansionMap() map[string][]string {
	// use a func instead of var to avoid accidentally modifying the map
	return map[string][]string{
		DisableUnsafeOperations: {
			WCOWDisableGMSA,
			DisableWritableFileShares,
			VSMBNoDirectMap,
			DisableHostProcessContainer,
		},
	}
}
