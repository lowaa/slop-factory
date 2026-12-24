// Prints each Vulkan device's index and PCI address. ggml chooses a card by
// that index, which can differ from the order on the PCI bus.
#include <stdio.h>
#include <vulkan/vulkan.h>

enum { MAX = 32 };

int main(void) {
  VkApplicationInfo app = {.sType = VK_STRUCTURE_TYPE_APPLICATION_INFO, .apiVersion = VK_API_VERSION_1_2};
  VkInstanceCreateInfo info = {.sType = VK_STRUCTURE_TYPE_INSTANCE_CREATE_INFO, .pApplicationInfo = &app};
  VkInstance instance;
  if (vkCreateInstance(&info, NULL, &instance) != VK_SUCCESS) return 1;
  VkPhysicalDevice cards[MAX];
  uint32_t count = MAX;
  if (vkEnumeratePhysicalDevices(instance, &count, cards) < 0) return 1;
  for (uint32_t i = 0; i < count; i++) {
    VkPhysicalDevicePCIBusInfoPropertiesEXT pci = {.sType = VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_PCI_BUS_INFO_PROPERTIES_EXT};
    VkPhysicalDeviceProperties2 properties = {.sType = VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_PROPERTIES_2, .pNext = &pci};
    vkGetPhysicalDeviceProperties2(cards[i], &properties);
    // The software renderer has no address, and is no card.
    if (properties.properties.deviceType == VK_PHYSICAL_DEVICE_TYPE_CPU) continue;
    printf("%u %04x:%02x:%02x.%x\n", i, pci.pciDomain, pci.pciBus, pci.pciDevice, pci.pciFunction);
  }
  vkDestroyInstance(instance, NULL);
  return 0;
}
